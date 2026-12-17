// Package check compares the account with the built-in trading rules. It only
// reads; anything it cannot work out is Unknown, never OK.
package check

import (
	"fmt"
	"strconv"

	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/rules"
)

const (
	OK       = "ok"
	Violated = "violated"
	Unknown  = "unknown"
)

// Result is the verdict on one enabled built-in rule.
type Result struct {
	ID      string   `json:"id"`
	Rule    string   `json:"rule"`
	Status  string   `json:"status"`
	Details []string `json:"details"`
}

// Input is what is known about the account. An OK flag is false when that data
// failed to load or is out of date. Executions and ClosedPnl cover today.
type Input struct {
	Equity     string
	Positions  []bybit.Position
	Orders     []bybit.Order
	Executions []bybit.Execution
	ClosedPnl  []bybit.ClosedPnl

	WalletOK, PositionsOK, OrdersOK, TradesOK bool
}

type need int

const (
	wallet need = iota
	positions
	orders
	trades
)

var checks = map[string]struct {
	needs []need
	run   func(*Result, float64, Input)
}{
	"leverage":        {[]need{positions}, leverage},
	"stop_required":   {[]need{positions, orders}, stopRequired},
	"loss_per_trade":  {[]need{positions, orders, wallet}, lossPerTrade},
	"stop_before_liq": {[]need{positions, orders}, stopBeforeLiq},
	"no_add_losing":   {[]need{positions, trades}, noAddLosing},
	"opens_per_day":   {[]need{trades}, opensPerDay},
	"daily_loss":      {[]need{positions, trades, wallet}, dailyLoss},
}

// Run reports on every enabled built-in rule, in the order of v.
func Run(v rules.View, in Input) []Result {
	known := map[need]bool{wallet: in.WalletOK, positions: in.PositionsOK, orders: in.OrdersOK, trades: in.TradesOK}
	names := map[need]string{wallet: "钱包", positions: "持仓", orders: "挂单", trades: "成交记录"}
	out := []Result{}
	for _, rule := range v.Rules {
		c, ok := checks[rule.ID]
		if !ok || !rule.Enabled {
			continue
		}
		r := Result{ID: rule.ID, Rule: rule.Text(), Status: OK, Details: []string{}}
		for _, n := range c.needs {
			if !known[n] {
				r.unknown("%s数据不可用或已过期", names[n])
			}
		}
		if r.Status == OK {
			c.run(&r, rule.Value, in)
		}
		out = append(out, r)
	}
	return out
}

func (r *Result) violate(format string, args ...any) {
	r.Status = Violated
	r.Details = append(r.Details, fmt.Sprintf(format, args...))
}

// unknown never hides a violation already found.
func (r *Result) unknown(format string, args ...any) {
	if r.Status != Violated {
		r.Status = Unknown
	}
	r.Details = append(r.Details, fmt.Sprintf(format, args...))
}

func (r *Result) note(format string, args ...any) {
	r.Details = append(r.Details, fmt.Sprintf(format, args...))
}

func num(s string) (float64, bool) {
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil
}

func legName(symbol string, long bool) string {
	if long {
		return symbol + " 多单"
	}
	return symbol + " 空单"
}
