package web

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Arecardo/xr_crypto/internal/advisor"
	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/review"
	"github.com/Arecardo/xr_crypto/internal/rules"
	"github.com/Arecardo/xr_crypto/internal/watchlist"
)

func noGenerate() error { return nil }

func noReview(context.Context, int) (review.Report, error) { return review.Report{}, nil }

func testServer(t *testing.T) *httptest.Server {
	t.Helper()
	quotes := func() map[string]bybit.Quote {
		return map[string]bybit.Quote{"ANTUSDT": {Ticker: bybit.Ticker{Symbol: "ANTUSDT", LastPrice: "133.65"}, Connected: true}}
	}
	watch := Watchlist{Store: &watchlist.Store{Path: filepath.Join(t.TempDir(), "watch.json"), Default: "ANTUSDT"},
		Verify: func(context.Context, string) error { return nil }, Apply: func([]string) {}}
	srv := httptest.NewServer(Handler(quotes, NewAccount(nil).View, testAdvice, noGenerate, noReview, &rules.Store{Path: filepath.Join(t.TempDir(), "rules.json")}, watch))
	t.Cleanup(srv.Close)
	return srv
}

func get(t *testing.T, url, host string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Host = host
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestRejectsForeignHost(t *testing.T) {
	srv := testServer(t)
	for _, path := range []string{"/", "/events"} {
		for host, want := range map[string]int{"evil.example": 403, "evil.example:8080": 403, "127.0.0.1:8080": 200, "localhost:8080": 200} {
			if got := get(t, srv.URL+path, host).StatusCode; got != want {
				t.Errorf("%s Host %s = %d, want %d", path, host, got, want)
			}
		}
	}
}

func TestEventsCarryState(t *testing.T) {
	resp := get(t, testServer(t).URL+"/events", "localhost:8080")
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("content type = %s", ct)
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"data: ", `"lastPrice":"133.65"`, `"configured":false`, `"symbol":"ANTUSDT","ai":true`} {
		if !strings.Contains(line, want) {
			t.Errorf("event lacks %s: %s", want, line)
		}
	}
}

// fakeBybit answers the account endpoints; fail makes every data endpoint error.
func fakeBybit(t *testing.T, readOnly string, fail *atomic.Bool, dataCalls *atomic.Int32) *bybit.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v5/user/query-api" {
			io.WriteString(w, `{"retCode":0,"result":{"readOnly":`+readOnly+`}}`)
			return
		}
		dataCalls.Add(1)
		if fail.Load() {
			io.WriteString(w, `{"retCode":10016,"retMsg":"server busy"}`)
			return
		}
		io.WriteString(w, `{"retCode":0,"result":{"list":[{"totalEquity":"100","symbol":"ANTUSDT","size":"2"}],"balance":[{"coin":"USDT","walletBalance":"5"}]}}`)
	}))
	t.Cleanup(srv.Close)
	return bybit.NewClient(srv.URL, "k", "s")
}

func TestRefreshKeepsLastDataOnError(t *testing.T) {
	var fail atomic.Bool
	var calls atomic.Int32
	a := NewAccount(fakeBybit(t, "1", &fail, &calls))
	a.Refresh(context.Background())
	first := a.View()
	if !first.Configured || first.Wallet.Data.TotalEquity != "100" || len(first.Positions.Data) != 1 || len(first.Funding.Data) != 1 || len(first.Orders.Data) != 1 || len(first.Trades.Data.Executions) != 1 || len(first.Trades.Data.ClosedPnl) != 1 || first.Wallet.Error != "" {
		t.Fatalf("first = %+v", first)
	}
	fail.Store(true)
	a.Refresh(context.Background())
	v := a.View()
	if v.Wallet.Data.TotalEquity != "100" || len(v.Positions.Data) != 1 || len(v.Funding.Data) != 1 || len(v.Orders.Data) != 1 || len(v.Trades.Data.Executions) != 1 {
		t.Errorf("data lost: %+v", v)
	}
	for name, e := range map[string]string{"wallet": v.Wallet.Error, "funding": v.Funding.Error, "positions": v.Positions.Error, "orders": v.Orders.Error, "trades": v.Trades.Error} {
		if !strings.Contains(e, "10016") {
			t.Errorf("%s error = %q", name, e)
		}
	}
	if !v.Wallet.UpdatedAt.Equal(first.Wallet.UpdatedAt) {
		t.Errorf("UpdatedAt must stay at last success")
	}
}

func TestNotReadOnlyNeverQueriesAccount(t *testing.T) {
	var fail atomic.Bool
	var calls atomic.Int32
	a := NewAccount(fakeBybit(t, "0", &fail, &calls))
	a.Refresh(context.Background())
	a.Refresh(context.Background())
	if calls.Load() != 0 {
		t.Errorf("account endpoints called %d times", calls.Load())
	}
	v := a.View()
	for _, e := range []string{v.Wallet.Error, v.Funding.Error, v.Positions.Error, v.Orders.Error, v.Trades.Error} {
		if !strings.Contains(e, "只读") {
			t.Errorf("error = %q", e)
		}
	}
}

func testAdvice() advisor.View {
	return advisor.View{Records: []advisor.Record{{Model: "m", Advice: advisor.Advice{Summary: "先观望"}}}}
}

func TestAdviceEndpoint(t *testing.T) {
	srv := testServer(t)
	resp := get(t, srv.URL+"/advice", "localhost:8080")
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"summary":"先观望"`) {
		t.Errorf("status %d body %s", resp.StatusCode, body)
	}
	if got := get(t, srv.URL+"/advice", "evil.example").StatusCode; got != 403 {
		t.Errorf("foreign host = %d", got)
	}
}
