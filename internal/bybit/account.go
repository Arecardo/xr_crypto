package bybit

import (
	"context"
	"errors"
	"net/url"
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

func (c *Client) Positions(ctx context.Context) ([]Position, error) {
	params := url.Values{"category": {"linear"}, "settleCoin": {"USDT"}, "limit": {"200"}}
	var all []Position
	for {
		var res struct {
			List           []Position `json:"list"`
			NextPageCursor string     `json:"nextPageCursor"`
		}
		if err := c.get(ctx, "/v5/position/list", params, &res); err != nil {
			return nil, err
		}
		for _, p := range res.List {
			if p.Size != "" && p.Size != "0" {
				all = append(all, p)
			}
		}
		if res.NextPageCursor == "" || res.NextPageCursor == params.Get("cursor") {
			return all, nil
		}
		params.Set("cursor", res.NextPageCursor)
	}
}
