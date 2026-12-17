package bybit

import (
	"context"
	"encoding/json"
	"errors"
	"log"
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

// Stream keeps the latest ticker of one linear perpetual.
type Stream struct {
	PingEvery  time.Duration
	StaleAfter time.Duration // no ticker message for this long means the feed is dead

	url, symbol string
	mu          sync.Mutex
	quote       Quote
}

func NewStream(url, symbol string) *Stream {
	return &Stream{PingEvery: 20 * time.Second, StaleAfter: 30 * time.Second, url: url, symbol: symbol}
}

func (s *Stream) Latest() Quote {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.quote
}

// Run connects and reconnects with backoff until ctx is done.
func (s *Stream) Run(ctx context.Context) {
	backoff := time.Second
	for {
		received, err := s.session(ctx)
		s.mu.Lock()
		s.quote.Connected = false
		s.mu.Unlock()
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

	topic := "tickers." + s.symbol
	sub, _ := json.Marshal(map[string]any{"op": "subscribe", "args": []string{topic}})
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
		if msg.Topic != topic {
			continue
		}
		if err := s.apply(msg.Type, msg.Data); err != nil {
			return received, err
		}
		received = true
		deadline = time.Now().Add(s.StaleAfter)
	}
}

// apply merges a message into the quote: a delta only carries the changed fields.
func (s *Stream) apply(kind string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.quote.Ticker
	if kind == "snapshot" {
		t = Ticker{}
	}
	if err := json.Unmarshal(data, &t); err != nil {
		return err
	}
	s.quote = Quote{Ticker: t, Connected: true, UpdatedAt: time.Now()}
	return nil
}
