package check

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/rules"
)

func view(t *testing.T) rules.View {
	t.Helper()
	v, err := (&rules.Store{Path: filepath.Join(t.TempDir(), "r.json")}).View()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// short is 10 units short from 100, marked 100, liquidation 115.
func short() bybit.Position {
	return bybit.Position{Symbol: "ANTUSDT", Side: "Sell", Size: "10", AvgPrice: "100", MarkPrice: "100",
		UnrealisedPnl: "0", Leverage: "15", LiqPrice: "115"}
}

func input() Input {
	return Input{Equity: "1000", Positions: []bybit.Position{short()}, WalletOK: true, PositionsOK: true, OrdersOK: true, TradesOK: true}
}

func stopOrder(trigger, qty string) bybit.Order {
	return bybit.Order{Symbol: "ANTUSDT", Side: "Buy", StopOrderType: "PartialStopLoss", TriggerPrice: trigger, Qty: qty, ReduceOnly: true}
}

func fill(order, side, price, qty, closed string, at string) bybit.Execution {
	return bybit.Execution{Symbol: "ANTUSDT", OrderID: order, Side: side, ExecPrice: price, ExecQty: qty, ClosedSize: closed, ExecType: "Trade", ExecTime: at}
}

func expect(t *testing.T, in Input, id, status, detail string) {
	t.Helper()
	for _, r := range Run(view(t), in) {
		if r.ID != id {
			continue
		}
		if r.Status != status || !strings.Contains(strings.Join(r.Details, ";"), detail) {
			t.Errorf("%s = %s %q, want %s containing %q", id, r.Status, r.Details, status, detail)
		}
		return
	}
	t.Errorf("no result for %s", id)
}

func TestNoPositionsNoTradesAllPass(t *testing.T) {
	in := input()
	in.Positions = nil
	got := Run(view(t), in)
	if len(got) != 7 {
		t.Fatalf("results = %d, want 7", len(got))
	}
	for _, r := range got {
		if r.Status != OK {
			t.Errorf("%s = %s %q", r.ID, r.Status, r.Details)
		}
	}
}

func TestMissingDataIsNeverOK(t *testing.T) {
	for _, r := range Run(view(t), Input{}) {
		if r.Status != Unknown {
			t.Errorf("%s = %s with no data", r.ID, r.Status)
		}
	}
}

func TestDisabledRuleOmitted(t *testing.T) {
	v := view(t)
	v.Rules[0].Enabled = false
	for _, r := range Run(v, input()) {
		if r.ID == "leverage" {
			t.Error("disabled rule reported")
		}
	}
}

func TestLeverage(t *testing.T) {
	in := input()
	expect(t, in, "leverage", OK, "")
	in.Positions[0].Leverage = "25"
	expect(t, in, "leverage", Violated, "ANTUSDT 空单杠杆 25 倍")
}

func TestStopRequired(t *testing.T) {
	in := input()
	expect(t, in, "stop_required", Violated, "没有止损")

	in.Positions[0].StopLoss = "105"
	expect(t, in, "stop_required", OK, "")

	in.Positions[0].StopLoss = ""
	in.Orders = []bybit.Order{stopOrder("105", "4")}
	expect(t, in, "stop_required", Violated, "只覆盖 4/10")

	in.Orders = append(in.Orders, stopOrder("106", "6"))
	expect(t, in, "stop_required", OK, "")

	// A take-profit sits on the winning side and protects nothing.
	in.Orders = []bybit.Order{stopOrder("95", "10")}
	expect(t, in, "stop_required", Violated, "没有止损")

	// A conditional entry that is not reduce-only is not a stop.
	in.Orders = []bybit.Order{{Symbol: "ANTUSDT", Side: "Buy", StopOrderType: "Stop", TriggerPrice: "105", Qty: "10"}}
	expect(t, in, "stop_required", Violated, "没有止损")

	in.Orders = []bybit.Order{trailingOrder("103")}
	in.Positions[0].TrailingStop = "3"
	expect(t, in, "stop_required", OK, "")
}

func TestLossPerTrade(t *testing.T) {
	in := input() // limit: 2% of 1000 = 20
	in.Positions[0].StopLoss = "101.5"
	expect(t, in, "loss_per_trade", OK, "")
	in.Positions[0].StopLoss = "105"
	expect(t, in, "loss_per_trade", Violated, "亏损约 50.00")

	in.Positions[0].StopLoss = ""
	expect(t, in, "loss_per_trade", Unknown, "止损")

	// 4 units stop at 101, the remaining 6 at 102: 4 + 12 = 16.
	in.Orders = []bybit.Order{stopOrder("102", "6"), stopOrder("101", "4")}
	expect(t, in, "loss_per_trade", OK, "")

	// The covered part alone already breaks the limit.
	in.Orders = []bybit.Order{stopOrder("110", "4")}
	expect(t, in, "loss_per_trade", Violated, "40.00")

	in.Orders, in.Positions[0].TrailingStop = []bybit.Order{trailingOrder("103")}, "3"
	expect(t, in, "loss_per_trade", Unknown, "追踪止损")
}

func TestStopBeforeLiquidation(t *testing.T) {
	in := input()
	expect(t, in, "stop_before_liq", Unknown, "没有固定止损价")
	in.Positions[0].StopLoss = "110"
	expect(t, in, "stop_before_liq", OK, "")
	in.Positions[0].StopLoss = "116"
	expect(t, in, "stop_before_liq", Violated, "强平价 115")
	in.Positions[0].LiqPrice = ""
	expect(t, in, "stop_before_liq", OK, "")
}

func TestOpensPerDay(t *testing.T) {
	in := input()
	in.Executions = []bybit.Execution{
		fill("a", "Sell", "100", "1", "0", "1"), fill("a", "Sell", "100", "1", "0", "2"), // one order
		fill("b", "Sell", "100", "1", "", "3"), fill("c", "Sell", "100", "1", "0", "4"),
		fill("d", "Buy", "99", "1", "1", "5"), // closing
		{Symbol: "ANTUSDT", OrderID: "f", ExecType: "Funding", ExecQty: "10", ExecTime: "6"},
	}
	expect(t, in, "opens_per_day", OK, "今天开仓 3 次")
	in.Executions = append(in.Executions, fill("e", "Sell", "100", "1", "0", "7"))
	expect(t, in, "opens_per_day", Violated, "今天开仓 4 次")
}

func TestDailyLoss(t *testing.T) {
	in := input() // limit: 5% of 1000 = 50
	in.ClosedPnl = []bybit.ClosedPnl{{Symbol: "ANTUSDT", ClosedPnl: "-30"}}
	in.Positions[0].UnrealisedPnl = "-19"
	expect(t, in, "daily_loss", OK, "49.00")
	in.Positions[0].UnrealisedPnl = "-20"
	expect(t, in, "daily_loss", Violated, "50.00")
	in.Equity = ""
	expect(t, in, "daily_loss", Unknown, "权益")
}

func TestNoAddingToLoser(t *testing.T) {
	// Short 10 at 100 now; the last order added 5 at 102, so the average before
	// it was 98 and 102 was a loss.
	in := input()
	in.Executions = []bybit.Execution{fill("a", "Sell", "102", "5", "0", "1")}
	expect(t, in, "no_add_losing", Violated, "ANTUSDT 空单")

	// Adding at 98 means the average was 102: in profit.
	in.Executions = []bybit.Execution{fill("a", "Sell", "98", "5", "0", "1")}
	expect(t, in, "no_add_losing", OK, "")

	// Opening from nothing is not adding, however the fills of one order walk.
	in.Executions = []bybit.Execution{fill("a", "Sell", "101", "5", "0", "1"), fill("a", "Sell", "99", "5", "0", "2")}
	expect(t, in, "no_add_losing", OK, "")

	// Added while losing, then closed out entirely: the closed record supplies the average.
	in.Positions = nil
	in.Executions = []bybit.Execution{fill("add", "Sell", "103", "5", "0", "1"), fill("out", "Buy", "104", "10", "10", "2")}
	in.ClosedPnl = []bybit.ClosedPnl{{Symbol: "ANTUSDT", OrderID: "out", AvgEntryPrice: "101.5", ClosedPnl: "-25"}}
	expect(t, in, "no_add_losing", Violated, "ANTUSDT 空单")

	// Without that record it cannot be worked out.
	in.ClosedPnl = nil
	expect(t, in, "no_add_losing", Unknown, "ANTUSDT")

	// History that does not add up to the current position is not a pass.
	in = input()
	in.Executions = []bybit.Execution{fill("a", "Sell", "98", "50", "0", "1")}
	expect(t, in, "no_add_losing", Unknown, "ANTUSDT")
}

// Gains on open positions must not hide what has already been lost today.
func TestDailyLossIsNotOffsetByFloatingProfit(t *testing.T) {
	in := input() // limit: 50
	in.ClosedPnl = []bybit.ClosedPnl{{Symbol: "ANTUSDT", ClosedPnl: "-200"}}
	in.Positions[0].UnrealisedPnl = "250"
	expect(t, in, "daily_loss", Violated, "200.00")
	// One position's gain does not cancel another's loss either.
	in.ClosedPnl = nil
	other := short()
	other.Symbol, other.UnrealisedPnl = "BTCUSDT", "-60"
	in.Positions = append(in.Positions, other)
	expect(t, in, "daily_loss", Violated, "浮亏 -60.00")
}

// trailingOrder is how an open trailing stop on the short is listed. Before
// activation its trigger is the activation price, on the winning side.
func trailingOrder(trigger string) bybit.Order {
	return bybit.Order{Symbol: "ANTUSDT", Side: "Buy", StopOrderType: "TrailingStop", TriggerPrice: trigger, ReduceOnly: true}
}

func TestTrailingStopCountsOnlyOnceActive(t *testing.T) {
	in := input() // marked 100
	in.Positions[0].TrailingStop = "3"
	in.Orders = []bybit.Order{trailingOrder("103")} // above the mark: following the price
	expect(t, in, "stop_required", OK, "")

	in.Orders = []bybit.Order{trailingOrder("90")} // waiting for the price to get there
	expect(t, in, "stop_required", Violated, "还没激活")

	in.Orders = nil // cannot tell
	expect(t, in, "stop_required", Unknown, "追踪止损是否已激活")

	// Fixed stops that cover everything settle it either way.
	in.Positions[0].StopLoss = "101"
	expect(t, in, "stop_required", OK, "")
}

func TestNoLiquidationPriceUnderPortfolioMargin(t *testing.T) {
	in := input()
	in.Positions[0].StopLoss = "105"
	in.Positions[0].LiqPrice, in.Positions[0].Leverage = "", ""
	expect(t, in, "stop_before_liq", Unknown, "组合保证金")
	in.Positions[0].LiqPrice, in.Positions[0].Leverage = "?", "10"
	expect(t, in, "stop_before_liq", Unknown, "强平价无法解析")
}
