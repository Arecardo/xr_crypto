package advisor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/check"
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
	Orders         []bybit.Order
	OrdersAt       time.Time
	OrdersError    string
	Wallet         *bybit.Wallet
	WalletAt       time.Time
	WalletError    string
	Funding        []bybit.FundingCoin
	FundingAt      time.Time
	FundingError   string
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
	Orders         []bybit.Order       `json:"orders"`
	Rules          string              `json:"rules,omitempty"` // set by the user
	Checks         []check.Result      `json:"checks,omitempty"`
}

// NewGather reads market data for the watched contracts the model should look at
// and every contract held or with an open order. rules returns the user's trading rules and checks the program's
// verdicts on them; either may be nil.
func NewGather(market *bybit.Client, watch func() ([]string, error), rules func() (string, error), checks func() []check.Result, account func() Account, now func() time.Time) Gather {
	return func(ctx context.Context) (Snapshot, error) {
		acc := account()
		s := Snapshot{Now: now(), Positions: []bybit.Position{}, Orders: []bybit.Order{}}
		var symbols []string
		add := func(sym string) {
			if !slices.Contains(symbols, sym) {
				symbols = append(symbols, sym)
			}
		}
		watched, err := watch()
		if err != nil {
			return s, err
		}
		for _, sym := range watched {
			add(sym)
		}
		if rules != nil {
			if s.Rules, err = rules(); err != nil {
				return s, err
			}
		}
		if acc.Configured {
			if checks != nil {
				s.Checks = checks()
			}
			// An unreadable position list must never look like "no positions".
			if acc.PositionsError != "" {
				return s, fmt.Errorf("持仓查询失败,暂不生成建议: %s", acc.PositionsError)
			}
			if acc.PositionsAt.IsZero() || s.Now.Round(0).Sub(acc.PositionsAt.Round(0)) > freshWithin {
				return s, ErrNotReady
			}
			// Likewise, unread orders must never look like "no stop loss".
			if acc.OrdersError != "" {
				return s, fmt.Errorf("挂单查询失败,暂不生成建议: %s", acc.OrdersError)
			}
			if acc.OrdersAt.IsZero() || s.Now.Round(0).Sub(acc.OrdersAt.Round(0)) > freshWithin {
				return s, ErrNotReady
			}
			s.PositionsKnown = true
			s.Orders = append(s.Orders, acc.Orders...)
			s.Positions = append(s.Positions, acc.Positions...)
			// An old balance is left out rather than passed off as current.
			current := func(at time.Time, failure string) bool {
				return failure == "" && !at.IsZero() && s.Now.Round(0).Sub(at.Round(0)) <= freshWithin
			}
			if current(acc.WalletAt, acc.WalletError) {
				s.Wallet = acc.Wallet
			}
			if current(acc.FundingAt, acc.FundingError) {
				s.Funding = acc.Funding
			}
			for _, p := range acc.Positions {
				add(p.Symbol)
			}
			for _, o := range acc.Orders {
				add(o.Symbol)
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
