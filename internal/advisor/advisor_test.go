package advisor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/check"
)

var threeSlots = []Slot{{8, 0}, {14, 0}, {20, 0}}

func at(day, hour, min int) time.Time {
	return time.Date(2026, 12, day, hour, min, 0, 0, time.Local)
}

func TestLastSlot(t *testing.T) {
	for _, tc := range []struct{ now, want time.Time }{
		{at(17, 7, 59), at(16, 20, 0)},
		{at(17, 8, 0), at(17, 8, 0)},
		{at(17, 23, 0), at(17, 20, 0)},
	} {
		if got := LastSlot(tc.now, threeSlots); !got.Equal(tc.want) {
			t.Errorf("LastSlot(%v) = %v, want %v", tc.now, got, tc.want)
		}
	}
	if got := NextSlot(at(17, 21, 0), threeSlots); !got.Equal(at(18, 8, 0)) {
		t.Errorf("NextSlot = %v", got)
	}
}

func TestParseTimes(t *testing.T) {
	got, err := ParseTimes("20:00, 08:30")
	if err != nil || len(got) != 2 || got[0] != (Slot{8, 30}) {
		t.Errorf("got %v %v", got, err)
	}
	for _, bad := range []string{"", "25:00", "8", "08:00,x"} {
		if _, err := ParseTimes(bad); err == nil {
			t.Errorf("ParseTimes(%q) must fail", bad)
		}
	}
}

type harness struct {
	now        time.Time
	calls      int
	gatherErr  error
	analystErr error
	path       string
}

func (h *harness) new() *Advisor {
	return New(Config{
		Times: threeSlots, Path: h.path,
		Gather: func(context.Context) (Snapshot, error) { return Snapshot{}, h.gatherErr },
		Analyst: func(context.Context, Snapshot) (Advice, string, error) {
			h.calls++
			return Advice{Summary: "s"}, "m", h.analystErr
		},
		Now: func() time.Time { return h.now },
	})
}

func newHarness(t *testing.T) *harness {
	return &harness{now: at(17, 9, 0), path: filepath.Join(t.TempDir(), "data", "advice.json")}
}

func TestOncePerSlotAcrossRestart(t *testing.T) {
	h := newHarness(t)
	a := h.new()
	a.Tick(context.Background())
	a.Tick(context.Background())
	h.now = at(17, 10, 0)
	b := h.new() // restart
	b.Tick(context.Background())
	if h.calls != 1 || len(b.View().Records) != 1 {
		t.Fatalf("calls = %d, records = %d", h.calls, len(b.View().Records))
	}
	h.now = at(17, 14, 1)
	b.Tick(context.Background())
	if h.calls != 2 || !b.View().Records[0].At.Equal(h.now) {
		t.Errorf("calls = %d, newest first = %v", h.calls, b.View().Records)
	}
}

func TestRetryLimit(t *testing.T) {
	h := newHarness(t)
	h.analystErr = errors.New("boom")
	a := h.new()
	for range 100 { // 50 minutes of ticks
		a.Tick(context.Background())
		h.now = h.now.Add(30 * time.Second)
	}
	if h.calls != 3 || a.View().Error != "boom" || len(a.View().Records) != 0 {
		t.Errorf("calls = %d view = %+v", h.calls, a.View())
	}
	h.now, h.analystErr = at(17, 14, 0), nil
	a.Tick(context.Background())
	if h.calls != 4 || a.View().Error != "" {
		t.Errorf("new slot: calls = %d error = %q", h.calls, a.View().Error)
	}
}

func TestGatherFailureNotCounted(t *testing.T) {
	h := newHarness(t)
	a := h.new()
	h.gatherErr = ErrNotReady
	a.Tick(context.Background())
	if a.View().Error != "" {
		t.Errorf("not ready is not an error: %q", a.View().Error)
	}
	h.gatherErr = errors.New("持仓不可用")
	for range 10 {
		a.Tick(context.Background())
	}
	if h.calls != 0 || a.View().Error != "持仓不可用" {
		t.Fatalf("calls = %d error = %q", h.calls, a.View().Error)
	}
	h.gatherErr = nil
	a.Tick(context.Background())
	if h.calls != 1 {
		t.Errorf("calls = %d", h.calls)
	}
}

func TestKeeps90(t *testing.T) {
	h := newHarness(t)
	a := h.new()
	for i := range 95 {
		h.now = at(17, 9, 0).AddDate(0, 0, i)
		a.Tick(context.Background())
	}
	if n := len(h.new().View().Records); n != 90 {
		t.Errorf("records = %d", n)
	}
}

func TestCorruptFilePreserved(t *testing.T) {
	h := newHarness(t)
	os.MkdirAll(filepath.Dir(h.path), 0o700)
	os.WriteFile(h.path, []byte("{broken"), 0o600)
	a := h.new()
	if a.View().Error == "" {
		t.Error("corrupt file must be reported")
	}
	a.Tick(context.Background())
	kept, _ := filepath.Glob(h.path + ".corrupt-*")
	if len(kept) != 1 || len(h.new().View().Records) != 1 {
		t.Errorf("kept = %v", kept)
	}
}

func marketServer(t *testing.T) *bybit.Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sym := r.URL.Query().Get("symbol")
		if r.URL.Path == "/v5/market/tickers" {
			io.WriteString(w, `{"retCode":0,"result":{"list":[{"symbol":"`+sym+`","lastPrice":"1"}]}}`)
			return
		}
		io.WriteString(w, `{"retCode":0,"result":{"list":[["1","1","1","1","1","1"]]}}`)
	}))
	t.Cleanup(srv.Close)
	return bybit.NewClient(srv.URL, "", "")
}

func TestGatherRefusesUnknownPositions(t *testing.T) {
	now := at(17, 9, 0)
	for name, tc := range map[string]struct {
		acc      Account
		notReady bool
	}{
		"not loaded": {Account{Configured: true}, true},
		"failing":    {Account{Configured: true, PositionsAt: now, PositionsError: "retCode 10003"}, false},
		"stale":      {Account{Configured: true, PositionsAt: now.Add(-time.Hour)}, true},
	} {
		_, err := NewGather(marketServer(t), watch("ANTUSDT"), nil, nil, func() Account { return tc.acc }, func() time.Time { return now })(context.Background())
		if err == nil || errors.Is(err, ErrNotReady) != tc.notReady {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func watch(symbols ...string) func() ([]string, error) {
	return func() ([]string, error) { return symbols, nil }
}

func TestGatherWatchlist(t *testing.T) {
	now := at(17, 9, 0)
	acc := Account{Configured: true, PositionsAt: now, OrdersAt: now, Positions: []bybit.Position{{Symbol: "BTCUSDT", Size: "1"}}}
	s, err := NewGather(marketServer(t), watch("ANTUSDT", "ETHUSDT"), nil, nil, func() Account { return acc }, func() time.Time { return now })(context.Background())
	if err != nil || len(s.Markets) != 3 {
		t.Fatalf("markets = %d, err = %v", len(s.Markets), err)
	}
	for i, want := range []string{"ANTUSDT", "ETHUSDT", "BTCUSDT"} { // watched first, then held
		if got := s.Markets[i].Ticker.Symbol; got != want {
			t.Errorf("market %d = %s, want %s", i, got, want)
		}
	}
	bad := func() ([]string, error) { return nil, errors.New("自选文件损坏") }
	if _, err := NewGather(marketServer(t), bad, nil, nil, func() Account { return acc }, func() time.Time { return now })(context.Background()); err == nil {
		t.Error("an unreadable watchlist must stop the request, not shrink it")
	}
}

func TestGatherSymbols(t *testing.T) {
	now := at(17, 9, 0)
	acc := Account{Configured: true, PositionsAt: now, OrdersAt: now, Positions: []bybit.Position{{Symbol: "BTCUSDT", Size: "1"}, {Symbol: "ANTUSDT", Size: "1"}},
		Wallet: &bybit.Wallet{TotalEquity: "100"}, WalletAt: now}
	checks := func() []check.Result { return []check.Result{{ID: "stop_required", Status: check.Violated}} }
	s, err := NewGather(marketServer(t), watch("ANTUSDT"), nil, checks, func() Account { return acc }, func() time.Time { return now })(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Markets) != 2 || !s.PositionsKnown || len(s.Markets[0].Hourly) != 1 || len(s.Markets[0].Daily) != 1 {
		t.Errorf("snapshot = %+v", s)
	}
	b, _ := json.Marshal(s)
	if !strings.Contains(string(b), `"totalEquity":"100"`) {
		t.Errorf("payload lacks equity: %s", b)
	}
	if !strings.Contains(string(b), `"status":"violated"`) {
		t.Errorf("payload lacks rule checks: %s", b)
	}
	u, err := NewGather(marketServer(t), watch("ANTUSDT"), nil, nil, func() Account { return Account{} }, func() time.Time { return now })(context.Background())
	if err != nil || u.PositionsKnown || len(u.Markets) != 1 {
		t.Errorf("unconfigured = %+v %v", u, err)
	}
}

// An old balance must not reach the model as if it were current.
func TestGatherLeavesOutStaleBalances(t *testing.T) {
	now := at(17, 9, 0)
	for name, tc := range map[string]struct {
		at    time.Time
		err   string
		known bool
	}{
		"fresh":   {now, "", true},
		"stale":   {now.Add(-time.Hour), "", false},
		"failing": {now, "retCode 10006", false},
		"never":   {time.Time{}, "", false},
	} {
		acc := Account{Configured: true, PositionsAt: now, OrdersAt: now,
			Wallet: &bybit.Wallet{TotalEquity: "100"}, WalletAt: tc.at, WalletError: tc.err,
			Funding: []bybit.FundingCoin{{Coin: "USDT"}}, FundingAt: tc.at, FundingError: tc.err}
		s, err := NewGather(marketServer(t), watch("ANTUSDT"), nil, nil, func() Account { return acc }, func() time.Time { return now })(context.Background())
		if err != nil || (s.Wallet != nil) != tc.known || (s.Funding != nil) != tc.known {
			t.Errorf("%s: wallet %v funding %v err %v", name, s.Wallet, s.Funding, err)
		}
	}
}
