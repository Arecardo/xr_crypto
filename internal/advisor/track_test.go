package advisor

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Arecardo/xr_crypto/internal/bybit"
)

func market(symbol, price string) Market {
	return Market{Ticker: bybit.Ticker{Symbol: symbol, LastPrice: price}}
}

func TestTracksExposure(t *testing.T) {
	s := Snapshot{
		Positions: []bybit.Position{{Symbol: "A", Side: "Sell"}, {Symbol: "H", Side: "Buy"}, {Symbol: "H", Side: "Sell"}},
		Markets:   []Market{market("A", "2"), market("B", "4"), market("H", "8")},
	}
	for _, tc := range []struct {
		symbol, action string
		price          float64
		exposure       int // 9 means unknown
	}{
		{"A", "加仓", 2, -1}, {"A", "减仓", 2, 1}, {"A", "平仓", 2, 1}, {"A", "持有", 2, 0},
		{"B", "开多", 4, 1}, {"B", "开空", 4, -1}, {"B", "观望", 4, 0},
		{"H", "加仓", 8, 9}, {"H", "持有", 8, 0},
	} {
		got := tracks([]Item{{Symbol: tc.symbol, Action: tc.action}}, s)[0]
		exposure := 9
		if got.Exposure != nil {
			exposure = *got.Exposure
		}
		if got.Price != tc.price || exposure != tc.exposure {
			t.Errorf("%s %s: price %v exposure %d", tc.symbol, tc.action, got.Price, exposure)
		}
	}
}

func TestBackfillsLaterPrices(t *testing.T) {
	now := at(17, 9, 0)
	path := filepath.Join(t.TempDir(), "advice.json")
	var asked []time.Time
	var priceErr error
	newAdvisor := func() *Advisor {
		return New(Config{
			Times: threeSlots, Path: path,
			Gather: func(context.Context) (Snapshot, error) { return Snapshot{Markets: []Market{market("B", "4")}}, nil },
			Analyst: func(context.Context, Snapshot) (Advice, string, error) {
				return Advice{Summary: "s", Items: []Item{{Symbol: "B", Action: "开多"}}}, "m", nil
			},
			PriceAt: func(_ context.Context, _ string, when time.Time) (float64, error) {
				asked = append(asked, when)
				return 5, priceErr
			},
			Now: func() time.Time { return now },
		})
	}
	oldest := func(a *Advisor) Track { r := a.View().Records; return r[len(r)-1].Tracks[0] }

	a := newAdvisor()
	a.Tick(context.Background())
	now = at(17, 14, 30) // not yet 6h
	a.Tick(context.Background())
	if len(asked) != 0 {
		t.Fatalf("too early: %v", asked)
	}
	priceErr = errors.New("down")
	now = at(17, 15, 2)
	a.Tick(context.Background())
	if oldest(a).Change6h != nil {
		t.Fatal("failed lookup must stay empty")
	}
	priceErr, asked = nil, nil
	a.Tick(context.Background())
	if c := oldest(a).Change6h; c == nil || math.Abs(*c-0.25) > 1e-9 || len(asked) != 1 || !asked[0].Equal(at(17, 15, 0)) {
		t.Fatalf("change = %v asked = %v", c, asked)
	}
	now = at(19, 9, 0) // was off for two days
	b := newAdvisor()
	b.Tick(context.Background())
	if c := oldest(b); c.Change24h == nil || c.Change6h == nil {
		t.Errorf("after restart: %+v", c)
	}
}

func TestGatherOrdersAndRules(t *testing.T) {
	now := at(17, 9, 0)
	rules := filepath.Join(t.TempDir(), "rules.md")
	acc := Account{Configured: true, PositionsAt: now, OrdersAt: now, Orders: []bybit.Order{{Symbol: "SOLUSDT", TriggerPrice: "9"}}}
	gather := func() (Snapshot, error) {
		return NewGather(marketServer(t), "ANTUSDT", rules, func() Account { return acc }, func() time.Time { return now })(context.Background())
	}

	s, err := gather()
	if err != nil || s.Rules != "" || len(s.Orders) != 1 || len(s.Markets) != 2 {
		t.Fatalf("no rules file: %+v %v", s, err)
	}
	os.WriteFile(rules, []byte("杠杆不超过 20 倍\n"), 0o600)
	if s, err = gather(); err != nil || s.Rules != "杠杆不超过 20 倍" {
		t.Errorf("rules = %q %v", s.Rules, err)
	}
	os.Remove(rules)
	os.Mkdir(rules, 0o700)
	if _, err = gather(); err == nil {
		t.Error("unreadable rules must stop generation")
	}
	os.Remove(rules)

	acc.OrdersError = "retCode 10016"
	if _, err = gather(); err == nil || errors.Is(err, ErrNotReady) {
		t.Errorf("failing orders: %v", err)
	}
	acc.OrdersError, acc.OrdersAt = "", time.Time{}
	if _, err = gather(); !errors.Is(err, ErrNotReady) {
		t.Errorf("orders not loaded: %v", err)
	}
}
