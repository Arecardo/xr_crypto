package bybit

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const MainnetPublicLinear = "wss://stream.bybit.com/v5/public/linear"

const maxBackoff = 30 * time.Second

type Ticker struct {
	Symbol       string `json:"symbol"`
	LastPrice    string `json:"lastPrice"`
	MarkPrice    string `json:"markPrice"`
	Price24hPcnt string `json:"price24hPcnt"`
	HighPrice24h string `json:"highPrice24h"`
	LowPrice24h  string `json:"lowPrice24h"`
	FundingRate  string `json:"fundingRate"`
}

type Quote struct {
	Ticker    Ticker    `json:"ticker"`
	Connected bool      `json:"connected"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Stream keeps the latest ticker of each followed linear perpetual.
type Stream struct {
	PingEvery  time.Duration
	StaleAfter time.Duration // no ticker message for this long means the feed is dead

	url     string
	mu      sync.Mutex
	symbols []string
	changed chan struct{} // holds a signal while symbols changed since the session looked
	quotes  map[string]Quote
}

func NewStream(url string) *Stream {
	return &Stream{PingEvery: 20 * time.Second, StaleAfter: 30 * time.Second, url: url,
		changed: make(chan struct{}, 1), quotes: map[string]Quote{}}
}

// Set changes what is followed. A live connection is kept and told what was
// added or removed; reconnecting would blank every quote for a moment.
func (s *Stream) Set(symbols []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Equal(symbols, s.symbols) {
		return
	}
	s.symbols = slices.Clone(symbols)
	for symbol := range s.quotes {
		if !slices.Contains(symbols, symbol) {
			delete(s.quotes, symbol)
		}
	}
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *Stream) Latest() map[string]Quote {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.quotes)
}

// current takes the list and clears the change signal, in that order, so a
// change made in between is not lost.
func (s *Stream) current() []string {
	select {
	case <-s.changed:
	default:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.symbols)
}

func (s *Stream) disconnected() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for symbol, q := range s.quotes {
		q.Connected = false
		s.quotes[symbol] = q
	}
}

// Run connects and reconnects with backoff until ctx is done.
func (s *Stream) Run(ctx context.Context) {
	backoff := time.Second
	for {
		if len(s.current()) == 0 { // nothing to follow yet
			select {
			case <-ctx.Done():
				return
			case <-s.changed:
				continue
			}
		}
		received, err := s.session(ctx)
		s.disconnected()
		if ctx.Err() != nil {
			return
		}
		if received {
			backoff = time.Second
		}
		log.Printf("行情连接断开: %v; %s 后重连", err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func topics(symbols []string) []string {
	out := make([]string, len(symbols))
	for i, symbol := range symbols {
		out[i] = "tickers." + symbol
	}
	return out
}

func (s *Stream) session(ctx context.Context) (received bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	defer dialCancel()
	conn, _, err := websocket.Dial(dialCtx, s.url, nil)
	if err != nil {
		return false, err
	}
	defer conn.CloseNow()

	op := func(name string, symbols []string) error {
		if len(symbols) == 0 {
			return nil
		}
		msg, _ := json.Marshal(map[string]any{"op": name, "args": topics(symbols)})
		return conn.Write(ctx, websocket.MessageText, msg)
	}
	subscribed := s.current()
	if err := op("subscribe", subscribed); err != nil {
		return false, err
	}

	go func() {
		t := time.NewTicker(s.PingEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if conn.Write(ctx, websocket.MessageText, []byte(`{"op":"ping"}`)) != nil {
					return
				}
			}
		}
	}()

	// Follows the list: only the difference is sent, so a reorder sends nothing.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.changed:
			}
			want := s.current()
			removed := slices.DeleteFunc(slices.Clone(subscribed), func(x string) bool { return slices.Contains(want, x) })
			added := slices.DeleteFunc(slices.Clone(want), func(x string) bool { return slices.Contains(subscribed, x) })
			if op("unsubscribe", removed) != nil || op("subscribe", added) != nil {
				return // the read loop sees the broken connection
			}
			subscribed = want
		}
	}()

	deadline := time.Now().Add(s.StaleAfter)
	for {
		readCtx, readCancel := context.WithDeadline(ctx, deadline)
		_, data, err := conn.Read(readCtx)
		readCancel()
		if err != nil {
			return received, err
		}
		var msg struct {
			Op      string          `json:"op"`
			Success *bool           `json:"success"`
			RetMsg  string          `json:"ret_msg"`
			Topic   string          `json:"topic"`
			Type    string          `json:"type"`
			Data    json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			return received, err
		}
		if msg.Op == "subscribe" && msg.Success != nil && !*msg.Success {
			return received, errors.New("订阅失败: " + msg.RetMsg)
		}
		symbol, ok := strings.CutPrefix(msg.Topic, "tickers.")
		if !ok {
			continue
		}
		if err := s.apply(symbol, msg.Type, msg.Data); err != nil {
			return received, err
		}
		received = true
		deadline = time.Now().Add(s.StaleAfter)
	}
}

// apply merges a message into the quote: a delta only carries the changed fields.
// A message for a symbol that is no longer followed is dropped.
func (s *Stream) apply(symbol, kind string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(s.symbols, symbol) {
		return nil
	}
	t := s.quotes[symbol].Ticker
	if kind == "snapshot" {
		t = Ticker{}
	}
	if err := json.Unmarshal(data, &t); err != nil {
		return err
	}
	s.quotes[symbol] = Quote{Ticker: t, Connected: true, UpdatedAt: time.Now()}
	return nil
}
