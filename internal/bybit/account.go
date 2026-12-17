package bybit

import (
	"context"
	"errors"
	"net/url"
	"slices"
)

// Amounts stay as Bybit's strings: they are only displayed, never computed with.

type Coin struct {
	Coin          string `json:"coin"`
	Equity        string `json:"equity"`
	WalletBalance string `json:"walletBalance"`
	USDValue      string `json:"usdValue"`
	UnrealisedPnl string `json:"unrealisedPnl"`
}

type Wallet struct {
	TotalEquity      string `json:"totalEquity"`
	AvailableBalance string `json:"totalAvailableBalance"`
	WalletBalance    string `json:"totalWalletBalance"`
	PerpUPL          string `json:"totalPerpUPL"`
	Coins            []Coin `json:"coin"`
}

type FundingCoin struct {
	Coin            string `json:"coin"`
	WalletBalance   string `json:"walletBalance"`
	TransferBalance string `json:"transferBalance"`
}

type Position struct {
	Symbol        string `json:"symbol"`
	Side          string `json:"side"`
	Size          string `json:"size"`
	AvgPrice      string `json:"avgPrice"`
	MarkPrice     string `json:"markPrice"`
	PositionValue string `json:"positionValue"`
	UnrealisedPnl string `json:"unrealisedPnl"`
	Leverage      string `json:"leverage"`
	LiqPrice      string `json:"liqPrice"`
	TakeProfit    string `json:"takeProfit"`
	StopLoss      string `json:"stopLoss"`
	TrailingStop  string `json:"trailingStop"`
}

// Order is an unfilled order, including conditional and take-profit/stop-loss ones.
type Order struct {
	Symbol        string `json:"symbol"`
	Side          string `json:"side"`
	OrderType     string `json:"orderType"`
	StopOrderType string `json:"stopOrderType"`
	Price         string `json:"price"`
	Qty           string `json:"qty"`
	TriggerPrice  string `json:"triggerPrice"`
	TakeProfit    string `json:"takeProfit"`
	StopLoss      string `json:"stopLoss"`
	ReduceOnly    bool   `json:"reduceOnly"`
	OrderStatus   string `json:"orderStatus"`
	CreatedTime   string `json:"createdTime"`
}

// CheckReadOnly fails closed: anything but readOnly == 1 is rejected.
func (c *Client) CheckReadOnly(ctx context.Context) error {
	var res struct {
		ReadOnly int `json:"readOnly"`
	}
	if err := c.get(ctx, "/v5/user/query-api", url.Values{}, &res); err != nil {
		return err
	}
	if res.ReadOnly != 1 {
		return ErrNotReadOnly
	}
	return nil
}

func (c *Client) UnifiedWallet(ctx context.Context) (Wallet, error) {
	var res struct {
		List []Wallet `json:"list"`
	}
	if err := c.get(ctx, "/v5/account/wallet-balance", url.Values{"accountType": {"UNIFIED"}}, &res); err != nil {
		return Wallet{}, err
	}
	if len(res.List) == 0 {
		return Wallet{}, errors.New("未返回统一账户数据")
	}
	return res.List[0], nil
}

func (c *Client) FundingCoins(ctx context.Context) ([]FundingCoin, error) {
	var res struct {
		Balance []FundingCoin `json:"balance"`
	}
	err := c.get(ctx, "/v5/asset/transfer/query-account-coins-balance", url.Values{"accountType": {"FUND"}}, &res)
	return res.Balance, err
}

// openParams selects everything currently open in linear USDT contracts.
func openParams(limit string) url.Values {
	return url.Values{"category": {"linear"}, "settleCoin": {"USDT"}, "limit": {limit}}
}

// pages reads every page of a list.
func pages[T any](ctx context.Context, c *Client, path string, params url.Values) ([]T, error) {
	var all []T
	for {
		var res struct {
			List           []T    `json:"list"`
			NextPageCursor string `json:"nextPageCursor"`
		}
		if err := c.get(ctx, path, params, &res); err != nil {
			return nil, err
		}
		all = append(all, res.List...)
		// Bybit sends the cursor already URL-encoded; Encode would encode it again.
		cursor, err := url.PathUnescape(res.NextPageCursor)
		if err != nil {
			return nil, err
		}
		if cursor == "" || cursor == params.Get("cursor") {
			return all, nil
		}
		params.Set("cursor", cursor)
	}
}

func (c *Client) Positions(ctx context.Context) ([]Position, error) {
	all, err := pages[Position](ctx, c, "/v5/position/list", openParams("200"))
	return slices.DeleteFunc(all, func(p Position) bool { return p.Size == "" || p.Size == "0" }), err
}

func (c *Client) OpenOrders(ctx context.Context) ([]Order, error) {
	return pages[Order](ctx, c, "/v5/order/realtime", openParams("50"))
}
