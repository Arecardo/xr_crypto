package bybit

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Execution is one fill. ClosedSize is the part of it that reduced a position.
type Execution struct {
	Symbol     string `json:"symbol"`
	Side       string `json:"side"`
	OrderID    string `json:"orderId"`
	ExecPrice  string `json:"execPrice"`
	ExecQty    string `json:"execQty"`
	ClosedSize string `json:"closedSize"`
	ExecType   string `json:"execType"`
	ExecTime   string `json:"execTime"`
	ExecFee    string `json:"execFee"` // positive is paid

	// These say what created the order, e.g. a stop loss.
	CreateType    string `json:"createType"`
	StopOrderType string `json:"stopOrderType"`
}

// ClosedPnl is the realised result of one closing order.
type ClosedPnl struct {
	Symbol        string `json:"symbol"`
	OrderID       string `json:"orderId"`
	ClosedPnl     string `json:"closedPnl"`
	AvgEntryPrice string `json:"avgEntryPrice"`
	CreatedTime   string `json:"createdTime"`
	UpdatedTime   string `json:"updatedTime"` // when it was filled
}

// Bybit returns at most 7 days from since.
func sinceParams(since time.Time) url.Values {
	return url.Values{"category": {"linear"}, "startTime": {strconv.FormatInt(since.UnixMilli(), 10)}, "limit": {"100"}}
}

func (c *Client) Executions(ctx context.Context, since time.Time) ([]Execution, error) {
	params := sinceParams(since)
	params.Set("settleCoin", "USDT")
	return pages[Execution](ctx, c, "/v5/execution/list", params)
}

// The closed-pnl endpoint does not say which time it filters on. An order can be
// placed long before it fills, so ask this much further back.
const closedLookBack = 6 * 24 * time.Hour

// Bybit limits a query to 7 days, both ends included.
func windows(from, to time.Time, fetch func(params url.Values) error) error {
	const window = 7*24*time.Hour - time.Millisecond
	for start := from; !start.After(to); start = start.Add(window + time.Millisecond) {
		params := sinceParams(start)
		end := start.Add(window)
		if end.After(to) {
			end = to
		}
		params.Set("endTime", strconv.FormatInt(end.UnixMilli(), 10))
		if err := fetch(params); err != nil {
			return err
		}
	}
	return nil
}

// closedBetween returns the USDT closes filled from from to to. The endpoint
// has no settle-coin filter, so USDC contracts are dropped here.
func (c *Client) closedBetween(ctx context.Context, from, to time.Time) ([]ClosedPnl, error) {
	var all []ClosedPnl
	err := windows(from.Add(-closedLookBack), to, func(params url.Values) error {
		list, err := pages[ClosedPnl](ctx, c, "/v5/position/closed-pnl", params)
		all = append(all, list...)
		return err
	})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(p ClosedPnl) bool {
		ms, err := strconv.ParseInt(cmp.Or(p.UpdatedTime, p.CreatedTime), 10, 64)
		// An unreadable time is kept, so the caller sees it rather than losing it.
		return !strings.Contains(p.Symbol, "USDT") || (err == nil && ms < from.UnixMilli())
	}), nil
}

// ClosedPnl returns what was realised since since.
func (c *Client) ClosedPnl(ctx context.Context, since time.Time) ([]ClosedPnl, error) {
	return c.closedBetween(ctx, since, time.Now())
}

// History returns everything filled and realised between from and to, or an
// error: a partial answer would make the totals wrong.
func (c *Client) History(ctx context.Context, from, to time.Time) ([]Execution, []ClosedPnl, error) {
	var executions []Execution
	err := windows(from, to, func(params url.Values) error {
		params.Set("settleCoin", "USDT")
		list, err := pages[Execution](ctx, c, "/v5/execution/list", params)
		executions = append(executions, list...)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	closed, err := c.closedBetween(ctx, from, to)
	if err != nil {
		return nil, nil, err
	}
	return executions, closed, nil
}
