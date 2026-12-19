package bybit

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"slices"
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
	reset   chan struct{} // closed when symbols change, which ends the session
	quotes  map[string]Quote
}

func NewStream(url string) *Stream {
	return &Stream{PingEvery: 20 * time.Second, StaleAfter: 30 * time.Second, url: url,
		reset: make(chan struct{}), quotes: map[string]Quote{}}
}

// Set changes what is followed; the stream reconnects with the new list.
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
	close(s.reset)
	s.reset = make(chan struct{})
}

func (s *Stream) Latest() map[string]Quote {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.quotes)
}

func (s *Stream) current() ([]string, chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.symbols, s.reset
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
		symbols, reset := s.current()
		if len(symbols) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-reset:
				continue
			}
		}
		received, err := s.session(ctx, symbols, reset)
		s.disconnected()
		if ctx.Err() != nil {
			return
		}
		select {
		case <-reset: // the list changed: reconnect at once
			continue
		default:
		}
		if received {
			backoff = time.Second
		}
		log.Printf("行情连接断开: %v; %s 后重连", err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-reset:
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (s *Stream) session(ctx context.Context, symbols []string, reset <-chan struct{}) (received bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-reset:
			cancel()
		case <-ctx.Done():
		}
	}()

	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	defer dialCancel()
	conn, _, err := websocket.Dial(dialCtx, s.url, nil)
	if err != nil {
		return false, err
	}
	defer conn.CloseNow()

	topics := map[string]string{} // topic -> symbol
	var args []string
	for _, symbol := range symbols {
		topics["tickers."+symbol] = symbol
		args = append(args, "tickers."+symbol)
	}
	sub, _ := json.Marshal(map[string]any{"op": "subscribe", "args": args})
	if err := conn.Write(ctx, websocket.MessageText, sub); err != nil {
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
		symbol, ok := topics[msg.Topic]
		if !ok {
			continue
		}
		if err := s.apply(reset, symbol, msg.Type, msg.Data); err != nil {
			return received, err
		}
		received = true
		deadline = time.Now().Add(s.StaleAfter)
	}
}

// apply merges a message into the quote: a delta only carries the changed fields.
// A message that arrives after the list changed is dropped.
func (s *Stream) apply(reset <-chan struct{}, symbol, kind string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reset != reset {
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
