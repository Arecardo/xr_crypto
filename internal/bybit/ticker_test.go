package bybit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeWS runs script for each connection, after reading the subscribe message.
func fakeWS(t *testing.T, script func(ctx context.Context, n int32, sub string, c *websocket.Conn)) string {
	t.Helper()
	var conns atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		n := conns.Add(1)
		_, sub, err := c.Read(r.Context())
		if err != nil {
			return
		}
		script(r.Context(), n, string(sub), c)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func send(ctx context.Context, c *websocket.Conn, msg string) {
	c.Write(ctx, websocket.MessageText, []byte(msg))
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func start(t *testing.T, s *Stream) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

const snapshot = `{"topic":"tickers.ANTUSDT","type":"snapshot","data":{"symbol":"ANTUSDT","lastPrice":"133.65","markPrice":"133.80","price24hPcnt":"0.001","highPrice24h":"136","lowPrice24h":"125","fundingRate":"-0.0002"}}`

func TestSnapshotThenDelta(t *testing.T) {
	var sub atomic.Value
	url := fakeWS(t, func(ctx context.Context, _ int32, s string, c *websocket.Conn) {
		sub.Store(s)
		send(ctx, c, `{"success":true,"op":"subscribe"}`)
		send(ctx, c, snapshot)
		send(ctx, c, `{"topic":"tickers.ANTUSDT","type":"delta","data":{"symbol":"ANTUSDT","lastPrice":"134.00"}}`)
		<-ctx.Done()
	})
	s := NewStream(url)
	s.Set([]string{"ANTUSDT"})
	start(t, s)
	waitFor(t, "delta", func() bool { return s.Latest()["ANTUSDT"].Ticker.LastPrice == "134.00" })
	q := s.Latest()["ANTUSDT"]
	if q.Ticker.MarkPrice != "133.80" || q.Ticker.FundingRate != "-0.0002" || !q.Connected || q.UpdatedAt.IsZero() {
		t.Errorf("quote = %+v", q)
	}
	if got := sub.Load().(string); !strings.Contains(got, `"tickers.ANTUSDT"`) || !strings.Contains(got, `"subscribe"`) {
		t.Errorf("subscribe = %s", got)
	}
}

func TestReconnectAfterDrop(t *testing.T) {
	var subs atomic.Int32
	url := fakeWS(t, func(ctx context.Context, n int32, _ string, c *websocket.Conn) {
		subs.Add(1)
		if n == 1 {
			send(ctx, c, snapshot)
			time.Sleep(100 * time.Millisecond)
			return
		}
		<-ctx.Done()
	})
	s := NewStream(url)
	s.Set([]string{"ANTUSDT"})
	start(t, s)
	waitFor(t, "first quote", func() bool { return s.Latest()["ANTUSDT"].Connected })
	waitFor(t, "disconnect", func() bool { return !s.Latest()["ANTUSDT"].Connected })
	waitFor(t, "resubscribe", func() bool { return subs.Load() >= 2 })
	if s.Latest()["ANTUSDT"].Ticker.LastPrice != "133.65" {
		t.Errorf("last value should be kept while disconnected")
	}
}

func TestSilentConnectionIsStale(t *testing.T) {
	var subs atomic.Int32
	url := fakeWS(t, func(ctx context.Context, n int32, _ string, c *websocket.Conn) {
		subs.Add(1)
		if n == 1 {
			send(ctx, c, snapshot)
		}
		for { // only pongs from here on, which must not count as market data
			time.Sleep(20 * time.Millisecond)
			if c.Write(ctx, websocket.MessageText, []byte(`{"op":"pong","success":true}`)) != nil {
				return
			}
		}
	})
	s := NewStream(url)
	s.Set([]string{"ANTUSDT"})
	s.StaleAfter = 200 * time.Millisecond
	start(t, s)
	waitFor(t, "first quote", func() bool { return s.Latest()["ANTUSDT"].Connected })
	waitFor(t, "stale", func() bool { return !s.Latest()["ANTUSDT"].Connected })
	waitFor(t, "reconnect", func() bool { return subs.Load() >= 2 })
}

func tick(symbol, last string) string {
	return `{"topic":"tickers.` + symbol + `","type":"snapshot","data":{"symbol":"` + symbol + `","lastPrice":"` + last + `"}}`
}

func TestResubscribesWhenSymbolsChange(t *testing.T) {
	var subs atomic.Value // the latest subscribe message
	var conns atomic.Int32
	url := fakeWS(t, func(ctx context.Context, n int32, sub string, c *websocket.Conn) {
		conns.Store(n)
		subs.Store(sub)
		send(ctx, c, tick("ANTUSDT", "1"))
		send(ctx, c, tick("BTCUSDT", "2"))
		send(ctx, c, tick("ETHUSDT", "3")) // never subscribed: must be ignored
		<-ctx.Done()
	})
	s := NewStream(url)
	start(t, s)
	time.Sleep(50 * time.Millisecond)
	if len(s.Latest()) != 0 || conns.Load() != 0 {
		t.Fatal("must not connect without symbols")
	}

	s.Set([]string{"ANTUSDT"})
	waitFor(t, "first quote", func() bool { return s.Latest()["ANTUSDT"].Connected })
	s.Set([]string{"ANTUSDT"}) // unchanged: no reconnect
	s.Set([]string{"ANTUSDT", "BTCUSDT"})
	waitFor(t, "second connection", func() bool { return conns.Load() == 2 && s.Latest()["BTCUSDT"].Connected })
	if got := subs.Load().(string); !strings.Contains(got, `"tickers.ANTUSDT"`) || !strings.Contains(got, `"tickers.BTCUSDT"`) {
		t.Errorf("subscribe = %s", got)
	}
	if _, ok := s.Latest()["ETHUSDT"]; ok {
		t.Error("quote for a symbol that was not subscribed")
	}

	s.Set([]string{"ANTUSDT"})
	waitFor(t, "third connection", func() bool { return conns.Load() == 3 })
	time.Sleep(50 * time.Millisecond)
	if _, ok := s.Latest()["BTCUSDT"]; ok {
		t.Error("removed symbol still has a quote")
	}
}
