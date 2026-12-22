package bybit

import (
	"context"
	"maps"
	"net/url"
	"strconv"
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

func (c *Client) ClosedPnl(ctx context.Context, since time.Time) ([]ClosedPnl, error) {
	return pages[ClosedPnl](ctx, c, "/v5/position/closed-pnl", sinceParams(since))
}

// History returns everything filled and realised between from and to, or an
// error: a partial answer would make the totals wrong.
func (c *Client) History(ctx context.Context, from, to time.Time) ([]Execution, []ClosedPnl, error) {
	var executions []Execution
	var closed []ClosedPnl
	// Bybit limits a query to 7 days, both ends included.
	const window = 7*24*time.Hour - time.Millisecond
	for start := from; !start.After(to); start = start.Add(window + time.Millisecond) {
		params := sinceParams(start)
		end := start.Add(window)
		if end.After(to) {
			end = to
		}
		params.Set("endTime", strconv.FormatInt(end.UnixMilli(), 10))

		byCoin := maps.Clone(params)
		byCoin.Set("settleCoin", "USDT")
		e, err := pages[Execution](ctx, c, "/v5/execution/list", byCoin)
		if err != nil {
			return nil, nil, err
		}
		p, err := pages[ClosedPnl](ctx, c, "/v5/position/closed-pnl", params)
		if err != nil {
			return nil, nil, err
		}
		executions, closed = append(executions, e...), append(closed, p...)
	}
	return executions, closed, nil
}
