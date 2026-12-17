package advisor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Arecardo/xr_crypto/internal/bybit"
)

// ErrNotReady means the account has not been read yet; try again shortly.
var ErrNotReady = errors.New("账户数据尚未就绪")

const freshWithin = time.Minute

// Account is what the console currently knows about the account.
type Account struct {
	Configured     bool
	Positions      []bybit.Position
	PositionsAt    time.Time
	PositionsError string
	Wallet         *bybit.Wallet
	Funding        []bybit.FundingCoin
}

type Market struct {
	Ticker bybit.Ticker   `json:"ticker"`
	Hourly []bybit.Candle `json:"hourly"`
	Daily  []bybit.Candle `json:"daily"`
}

// Snapshot is everything sent to the model. It must never hold credentials.
type Snapshot struct {
	Now            time.Time           `json:"now"`
	PositionsKnown bool                `json:"positionsKnown"`
	Positions      []bybit.Position    `json:"positions"`
	Wallet         *bybit.Wallet       `json:"unifiedWallet,omitempty"`
	Funding        []bybit.FundingCoin `json:"fundingWallet,omitempty"`
	Markets        []Market            `json:"markets"`
}

// NewGather reads market data for symbol and every held contract.
func NewGather(market *bybit.Client, symbol string, account func() Account, now func() time.Time) Gather {
	return func(ctx context.Context) (Snapshot, error) {
		acc := account()
		s := Snapshot{Now: now(), Positions: []bybit.Position{}}
		symbols := []string{symbol}
		if acc.Configured {
			// An unreadable position list must never look like "no positions".
			if acc.PositionsError != "" {
				return s, fmt.Errorf("持仓查询失败,暂不生成建议: %s", acc.PositionsError)
			}
			if acc.PositionsAt.IsZero() || s.Now.Round(0).Sub(acc.PositionsAt.Round(0)) > freshWithin {
				return s, ErrNotReady
			}
			s.PositionsKnown = true
			s.Positions = append(s.Positions, acc.Positions...)
			s.Wallet, s.Funding = acc.Wallet, acc.Funding
			for _, p := range acc.Positions {
				if !slices.Contains(symbols, p.Symbol) {
					symbols = append(symbols, p.Symbol)
				}
			}
		}
		for _, sym := range symbols {
			var m Market
			var err error
			if m.Ticker, err = market.Ticker(ctx, sym); err != nil {
				return s, err
			}
			if m.Hourly, err = market.Candles(ctx, sym, "60", 72); err != nil {
				return s, err
			}
			if m.Daily, err = market.Candles(ctx, sym, "D", 30); err != nil {
				return s, err
			}
			s.Markets = append(s.Markets, m)
		}
		return s, nil
	}
}
