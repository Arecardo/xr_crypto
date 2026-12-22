package review

import (
	"strconv"
	"testing"
	"time"

	"github.com/Arecardo/xr_crypto/internal/bybit"
)

var now = time.Date(2026, 12, 23, 15, 0, 0, 0, time.Local)

func ms(daysAgo, hour int) string {
	d := time.Date(2026, 12, 23-daysAgo, hour, 0, 0, 0, time.Local)
	return strconv.FormatInt(d.UnixMilli(), 10)
}

func closed(id, symbol, pnl string, daysAgo int) bybit.ClosedPnl {
	return bybit.ClosedPnl{OrderID: id, Symbol: symbol, ClosedPnl: pnl, UpdatedTime: ms(daysAgo, 10)}
}

func exec(order string, daysAgo int, qty, closedSize, fee string) bybit.Execution {
	return bybit.Execution{Symbol: "ANTUSDT", Side: "Buy", OrderID: order, ExecType: "Trade", ExecQty: qty, ClosedSize: closedSize, ExecFee: fee, ExecTime: ms(daysAgo, 9)}
}

func TestSummaryCoversOnlyTheAskedDays(t *testing.T) {
	r, err := Build(nil, []bybit.ClosedPnl{
		closed("a", "ANTUSDT", "30", 0),
		closed("b", "BTCUSDT", "-10", 6),
		closed("c", "BTCUSDT", "-20", 1),
		closed("d", "ANTUSDT", "0", 1),
		closed("old", "ANTUSDT", "500", 7), // outside 7 days, but still listed
	}, now, 7, 0)
	if err != nil {
		t.Fatal(err)
	}
	if r.Pnl != 0 || r.Trades != 4 || r.Wins != 1 || r.Losses != 2 || r.WorstLoss != -20 {
		t.Errorf("summary = %+v", r)
	}
	if r.WinRate == nil || *r.WinRate != 0.25 || r.PayoffRatio == nil || *r.PayoffRatio != 2 {
		t.Errorf("rates = %v %v", r.WinRate, r.PayoffRatio)
	}
	if len(r.Closes) != 5 || r.Closes[0].Symbol != "ANTUSDT" || r.Closes[4].Pnl != 500 {
		t.Errorf("closes, newest first = %+v", r.Closes)
	}
	want := []Symbol{{"BTCUSDT", -30, 2}, {"ANTUSDT", 30, 2}} // worst first
	if len(r.BySymbol) != 2 || r.BySymbol[0] != want[0] || r.BySymbol[1] != want[1] {
		t.Errorf("by symbol = %+v", r.BySymbol)
	}
}

func TestNoTradesHasNoRates(t *testing.T) {
	r, err := Build(nil, nil, now, 7, 3)
	if err != nil || r.WinRate != nil || r.PayoffRatio != nil || len(r.ByDay) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestDaysFeesAndOpens(t *testing.T) {
	funding := bybit.Execution{Symbol: "ANTUSDT", ExecType: "Funding", ExecFee: "0.5", ExecTime: ms(1, 8), ExecQty: "9", Side: "Buy"}
	r, err := Build([]bybit.Execution{
		exec("o1", 1, "1", "0", "0.1"), exec("o1", 1, "1", "0", "0.1"), // one order, two fills
		exec("o2", 1, "1", "0", "0.1"),
		exec("x", 1, "1", "1", "0.2"), // only closes
		exec("o3", 0, "1", "", "0.1"),
		exec("old", 8, "1", "0", "7"),
		funding,
	}, []bybit.ClosedPnl{closed("x", "ANTUSDT", "-5", 1)}, now, 7, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Fees; got < 0.599 || got > 0.601 || r.Funding != 0.5 {
		t.Errorf("fees %v funding %v", r.Fees, r.Funding)
	}
	want := []Day{{Date: "2026-12-23", Opens: 1}, {Date: "2026-12-22", Pnl: -5, Trades: 1, Opens: 2, OverOpens: true}}
	if len(r.ByDay) != 2 || r.ByDay[0] != want[0] || r.ByDay[1] != want[1] {
		t.Errorf("by day = %+v", r.ByDay)
	}
}

// The closing fill says why the position closed.
func TestCloseReason(t *testing.T) {
	fill := func(order, create, stop, kind string) bybit.Execution {
		e := exec(order, 0, "1", "1", "0")
		e.CreateType, e.StopOrderType, e.ExecType = create, stop, kind
		return e
	}
	r, err := Build([]bybit.Execution{
		fill("sl", "CreateByStopLoss", "StopLoss", "Trade"),
		fill("psl", "", "PartialStopLoss", "Trade"),
		fill("tp", "CreateByPartialTakeProfit", "", "Trade"),
		fill("trail", "CreateByTrailingStop", "", "Trade"),
		fill("liq", "CreateByLiq", "", "BustTrade"),
		fill("manual", "CreateByUser", "UNKNOWN", "Trade"),
	}, []bybit.ClosedPnl{
		closed("sl", "A", "-1", 0), closed("psl", "B", "-1", 0), closed("tp", "C", "1", 0),
		closed("trail", "D", "1", 0), closed("liq", "E", "-1", 0), closed("manual", "F", "1", 0),
	}, now, 7, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range r.Closes {
		got[c.Symbol] = c.Reason
	}
	for symbol, want := range map[string]string{"A": "止损", "B": "止损", "C": "止盈", "D": "追踪止损", "E": "强平", "F": ""} {
		if got[symbol] != want {
			t.Errorf("%s: %q, want %q", symbol, got[symbol], want)
		}
	}
}

func TestUnreadableNumberIsAnError(t *testing.T) {
	if _, err := Build(nil, []bybit.ClosedPnl{closed("a", "ANTUSDT", "?", 0)}, now, 7, 0); err == nil {
		t.Error("bad pnl accepted")
	}
	if _, err := Build([]bybit.Execution{exec("o", 0, "1", "0", "?")}, nil, now, 7, 0); err == nil {
		t.Error("bad fee accepted")
	}
}
