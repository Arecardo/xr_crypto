package bybit

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
)

type Candle struct {
	Time   string `json:"time"`
	Open   string `json:"open"`
	High   string `json:"high"`
	Low    string `json:"low"`
	Close  string `json:"close"`
	Volume string `json:"volume"`
}

// Ticker is a one-off REST snapshot of a linear perpetual.
func (c *Client) Ticker(ctx context.Context, symbol string) (Ticker, error) {
	var res struct {
		List []Ticker `json:"list"`
	}
	if err := c.get(ctx, "/v5/market/tickers", url.Values{"category": {"linear"}, "symbol": {symbol}}, &res); err != nil {
		return Ticker{}, err
	}
	if len(res.List) == 0 {
		return Ticker{}, fmt.Errorf("没有 %s 的行情", symbol)
	}
	return res.List[0], nil
}

// Candles returns klines oldest first; interval is "60", "D" and so on.
func (c *Client) Candles(ctx context.Context, symbol, interval string, limit int) ([]Candle, error) {
	var res struct {
		List [][]string `json:"list"`
	}
	params := url.Values{"category": {"linear"}, "symbol": {symbol}, "interval": {interval}, "limit": {strconv.Itoa(limit)}}
	if err := c.get(ctx, "/v5/market/kline", params, &res); err != nil {
		return nil, err
	}
	candles := make([]Candle, 0, len(res.List))
	for _, r := range res.List {
		if len(r) < 6 {
			return nil, fmt.Errorf("%s: K 线数据格式异常", symbol)
		}
		candles = append(candles, Candle{Time: r[0], Open: r[1], High: r[2], Low: r[3], Close: r[4], Volume: r[5]})
	}
	slices.Reverse(candles) // Bybit sends newest first
	return candles, nil
}
