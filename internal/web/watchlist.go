package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/watchlist"
)

// Watchlist is the followed contracts. Verify checks that a new symbol exists on
// the exchange; Apply is told the whole list after every save.
type Watchlist struct {
	Store  *watchlist.Store
	Verify func(ctx context.Context, symbol string) error
	Apply  func(symbols []string)
}

type watchView struct {
	Symbols []watchlist.Entry `json:"symbols"`
	Max     int               `json:"max"`
}

// WatchRow is one followed contract with its live quote.
type WatchRow struct {
	watchlist.Entry
	Quote bybit.Quote `json:"quote"`
}

// WatchState is what the page shows of the watchlist.
type WatchState struct {
	Rows  []WatchRow `json:"rows"`
	Error string     `json:"error"`
}

func watchState(w Watchlist, quotes map[string]bybit.Quote) WatchState {
	list, err := w.Store.List()
	if err != nil {
		return WatchState{Rows: []WatchRow{}, Error: err.Error()}
	}
	rows := make([]WatchRow, len(list))
	for i, e := range list {
		rows[i] = WatchRow{e, quotes[e.Symbol]}
	}
	return WatchState{Rows: rows}
}

// handleWatchlist serves a writing endpoint that only writes the local list.
func handleWatchlist(mux *http.ServeMux, w Watchlist) {
	reply := func(rw http.ResponseWriter) {
		list, err := w.Store.List()
		if err != nil {
			http.Error(rw, err.Error(), http.StatusInternalServerError)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		rw.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(rw).Encode(watchView{list, watchlist.Max})
	}
	mux.HandleFunc("GET /watchlist", func(rw http.ResponseWriter, r *http.Request) { reply(rw) })
	mux.HandleFunc("POST /watchlist", func(rw http.ResponseWriter, r *http.Request) {
		if !sameOriginJSON(r) {
			http.Error(rw, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Symbols []watchlist.Entry `json:"symbols"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 64<<10)).Decode(&in); err != nil {
			http.Error(rw, "请求无法解析", http.StatusBadRequest)
			return
		}
		current, err := w.Store.List()
		if err != nil {
			http.Error(rw, err.Error(), http.StatusInternalServerError)
			return
		}
		for _, e := range in.Symbols {
			known := slices.ContainsFunc(current, func(c watchlist.Entry) bool { return c.Symbol == e.Symbol })
			if known {
				continue
			}
			// Format first, so a junk string never reaches the exchange.
			if err := watchlist.Validate(e.Symbol); err != nil {
				http.Error(rw, err.Error(), http.StatusBadRequest)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			err := w.Verify(ctx, e.Symbol)
			cancel()
			if err != nil {
				http.Error(rw, fmt.Sprintf("无法添加 %s: %v", e.Symbol, err), http.StatusBadRequest)
				return
			}
		}
		if err := w.Store.Save(in.Symbols); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		symbols := make([]string, len(in.Symbols))
		for i, e := range in.Symbols {
			symbols[i] = e.Symbol
		}
		w.Apply(symbols)
		reply(rw)
	})
}
