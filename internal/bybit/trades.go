package bybit

import (
	"context"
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
}

// ClosedPnl is the realised result of one closing order.
type ClosedPnl struct {
	Symbol        string `json:"symbol"`
	OrderID       string `json:"orderId"`
	ClosedPnl     string `json:"closedPnl"`
	AvgEntryPrice string `json:"avgEntryPrice"`
	CreatedTime   string `json:"createdTime"`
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
