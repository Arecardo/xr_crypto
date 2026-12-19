package bybit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

// The connection must survive every change to the list: a reconnect blanks every quote.
func TestChangingSymbolsKeepsTheConnection(t *testing.T) {
	var mu sync.Mutex
	var ops []string // "subscribe tickers.X" / "unsubscribe tickers.X", after the first message
	var conns atomic.Int32
	url := fakeWS(t, func(ctx context.Context, n int32, first string, c *websocket.Conn) {
		conns.Add(1)
		reply := func(msg string) {
			var m struct {
				Op   string   `json:"op"`
				Args []string `json:"args"`
			}
			json.Unmarshal([]byte(msg), &m)
			for _, topic := range m.Args {
				if m.Op == "subscribe" {
					send(ctx, c, tick(strings.TrimPrefix(topic, "tickers."), "1"))
				}
			}
		}
		reply(first)
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var m struct {
				Op   string   `json:"op"`
				Args []string `json:"args"`
			}
			json.Unmarshal(data, &m)
			if m.Op == "ping" {
				continue
			}
			mu.Lock()
			for _, a := range m.Args {
				ops = append(ops, m.Op+" "+a)
			}
			mu.Unlock()
			reply(string(data))
		}
	})
	seen := func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(ops, ";") }

	s := NewStream(url)
	start(t, s)
	time.Sleep(50 * time.Millisecond)
	if len(s.Latest()) != 0 || conns.Load() != 0 {
		t.Fatal("must not connect without symbols")
	}

	s.Set([]string{"ANTUSDT"})
	waitFor(t, "first quote", func() bool { return s.Latest()["ANTUSDT"].Connected })

	s.Set([]string{"BTCUSDT", "ANTUSDT"}) // one added
	waitFor(t, "btc", func() bool { return s.Latest()["BTCUSDT"].Connected })
	if got := seen(); got != "subscribe tickers.BTCUSDT" {
		t.Errorf("ops = %q", got)
	}

	s.Set([]string{"ANTUSDT", "BTCUSDT"}) // only the order
	time.Sleep(100 * time.Millisecond)
	if got := seen(); got != "subscribe tickers.BTCUSDT" {
		t.Errorf("a reorder sent %q", got)
	}
	if !s.Latest()["ANTUSDT"].Connected || !s.Latest()["BTCUSDT"].Connected {
		t.Error("a reorder disconnected the quotes")
	}

	s.Set([]string{"ANTUSDT"}) // one removed
	waitFor(t, "unsubscribe", func() bool { return strings.HasSuffix(seen(), "unsubscribe tickers.BTCUSDT") })
	if _, ok := s.Latest()["BTCUSDT"]; ok {
		t.Error("removed symbol still has a quote")
	}
	if !s.Latest()["ANTUSDT"].Connected || conns.Load() != 1 {
		t.Errorf("connected = %v, connections = %d", s.Latest()["ANTUSDT"].Connected, conns.Load())
	}
}
