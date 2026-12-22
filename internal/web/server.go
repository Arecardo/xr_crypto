package web

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/Arecardo/xr_crypto/internal/advisor"
	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/review"
	"github.com/Arecardo/xr_crypto/internal/rules"
)

//go:embed index.html
var indexHTML []byte

const pushEvery = time.Second

// Handler serves the page at /, pushes state over SSE at /events, serves the
// suggestion history at /advice (POST asks for one now), reads and saves the trading rules at /rules,
// the watchlist at /watchlist and the trade review at /review.
func Handler(quotes func() map[string]bybit.Quote, account func() AccountView, advice func() advisor.View, generate func() error, history func(context.Context, int) (review.Report, error), store *rules.Store, watch Watchlist) http.Handler {
	mux := http.NewServeMux()
	handleRules(mux, store)
	handleReview(mux, history)
	handleWatchlist(mux, watch)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(indexHTML)
	})
	mux.HandleFunc("GET /advice", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(advice())
	})
	// Spends money: only this page may ask.
	mux.HandleFunc("POST /advice", func(w http.ResponseWriter, r *http.Request) {
		if !sameOriginJSON(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if err := generate(); err != nil {
			http.Error(w, err.Error(), http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		t := time.NewTicker(pushEvery)
		defer t.Stop()
		for {
			view := account()
			data, err := json.Marshal(struct {
				Watch   WatchState  `json:"watch"`
				Account AccountView `json:"account"`
				Checks  RuleReport  `json:"checks"`
			}{watchState(watch, quotes()), view, Checks(store, view, time.Now())})
			if err != nil {
				return
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
				return
			}
			flusher.Flush()
			select {
			case <-r.Context().Done():
				return
			case <-t.C:
			}
		}
	})
	return localOnly(mux)
}

// localOnly rejects other Host names, so a DNS-rebinding page cannot read account data.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
