package web

import (
	"time"

	"github.com/Arecardo/xr_crypto/internal/check"
	"github.com/Arecardo/xr_crypto/internal/rules"
)

// Data older than this is not checked: it may hide a new position.
const checkFreshFor = time.Minute

// RuleReport is the rule checks as the page shows them.
type RuleReport struct {
	Results []check.Result `json:"results"`
	Error   string         `json:"error"` // the rules could not be read
}

func current[T any](s Section[T], now time.Time) bool {
	return s.Error == "" && !s.UpdatedAt.IsZero() && now.Round(0).Sub(s.UpdatedAt.Round(0)) < checkFreshFor
}

// Checks compares what is known about the account at now with the rules.
func Checks(store *rules.Store, v AccountView, now time.Time) RuleReport {
	settings, err := store.View()
	if err != nil {
		return RuleReport{Results: []check.Result{}, Error: err.Error()}
	}
	in := check.Input{
		Positions: v.Positions.Data, Orders: v.Orders.Data,
		Executions: v.Trades.Data.Executions, ClosedPnl: v.Trades.Data.ClosedPnl,
		Equity:      v.Wallet.Data.TotalEquity,
		WalletOK:    current(v.Wallet, now),
		PositionsOK: current(v.Positions, now),
		OrdersOK:    current(v.Orders, now),
		TradesOK:    current(v.Trades, now) && v.Trades.Data.Since.Equal(startOfDay(now)),
	}
	return RuleReport{Results: check.Run(settings, in)}
}
