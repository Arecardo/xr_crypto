package advisor

import (
	"context"
	"errors"
	"math"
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
	text, rulesErr := "", error(nil)
	rules := func() (string, error) { return text, rulesErr }
	acc := Account{Configured: true, PositionsAt: now, OrdersAt: now, Orders: []bybit.Order{{Symbol: "SOLUSDT", TriggerPrice: "9"}}}
	gather := func() (Snapshot, error) {
		return NewGather(marketServer(t), watch("ANTUSDT"), rules, nil, func() Account { return acc }, func() time.Time { return now })(context.Background())
	}

	s, err := gather()
	if err != nil || s.Rules != "" || len(s.Orders) != 1 || len(s.Markets) != 2 {
		t.Fatalf("no rules: %+v %v", s, err)
	}
	text = "杠杆不超过 20 倍"
	if s, err = gather(); err != nil || s.Rules != text {
		t.Errorf("rules = %q %v", s.Rules, err)
	}
	rulesErr = errors.New("broken")
	if _, err = gather(); err == nil {
		t.Error("unreadable rules must stop generation")
	}
	rulesErr = nil

	acc.OrdersError = "retCode 10016"
	if _, err = gather(); err == nil || errors.Is(err, ErrNotReady) {
		t.Errorf("failing orders: %v", err)
	}
	acc.OrdersError, acc.OrdersAt = "", time.Time{}
	if _, err = gather(); !errors.Is(err, ErrNotReady) {
		t.Errorf("orders not loaded: %v", err)
	}
}

// Filling in old prices must not hold up new suggestions when the network hangs.
func TestSlowBackfillIsBounded(t *testing.T) {
	h := newHarness(t)
	cfg := h.new().cfg
	asked := map[string]int{}
	cfg.PriceAt = func(ctx context.Context, symbol string, _ time.Time) (float64, error) {
		asked[symbol]++
		if symbol == "GONEUSDT" {
			return 0, errors.New("no such symbol")
		}
		<-ctx.Done()
		return 0, ctx.Err()
	}
	a := New(cfg)
	a.backfillFor = 50 * time.Millisecond
	for _, symbol := range []string{"GONEUSDT", "GONEUSDT", "SLOWUSDT", "NEXTUSDT"} {
		a.records = append(a.records, Record{At: at(15, 9, 0), Advice: Advice{Items: []Item{{Symbol: symbol}}}, Tracks: []Track{{Price: 1}}})
	}
	done := make(chan struct{})
	go func() { a.Tick(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("backfill did not give up")
	}
	if h.calls != 1 {
		t.Errorf("the suggestion was not made: %d", h.calls)
	}
	// A failing contract is asked once a pass, and nothing after the time is up.
	if asked["GONEUSDT"] != 1 || asked["SLOWUSDT"] != 1 || asked["NEXTUSDT"] != 0 {
		t.Errorf("asked = %v", asked)
	}
}
