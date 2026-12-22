package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/review"
	"github.com/Arecardo/xr_crypto/internal/rules"
)

// The history takes a dozen requests, so it is kept this long.
const historyFor = 5 * time.Minute

// Reviewer builds the review page on demand. A nil client means no API key.
type Reviewer struct {
	client *bybit.Client
	store  *rules.Store
	now    func() time.Time

	mu         sync.Mutex // held while fetching, so only one fetch runs
	since, at  time.Time
	executions []bybit.Execution
	closed     []bybit.ClosedPnl
}

func NewReviewer(client *bybit.Client, store *rules.Store) *Reviewer {
	return &Reviewer{client: client, store: store, now: time.Now}
}

// Report sums up the last days.
func (r *Reviewer) Report(ctx context.Context, days int) (review.Report, error) {
	if r.client == nil {
		return review.Report{}, errors.New("未配置 API key(BYBIT_API_KEY、BYBIT_API_SECRET)")
	}
	settings, err := r.store.View()
	if err != nil {
		return review.Report{}, err
	}
	var maxOpens float64
	for _, rule := range settings.Rules {
		if rule.ID == "opens_per_day" && rule.Enabled {
			maxOpens = rule.Value
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	since := review.Since(now, review.MaxDays)
	if !r.since.Equal(since) || now.Round(0).Sub(r.at.Round(0)) >= historyFor {
		if err := r.client.CheckReadOnly(ctx); err != nil {
			return review.Report{}, err
		}
		executions, closed, err := r.client.History(ctx, since, now)
		if err != nil {
			return review.Report{}, err
		}
		r.since, r.at, r.executions, r.closed = since, now, executions, closed
	}
	report, err := review.Build(r.executions, r.closed, now, days, maxOpens)
	report.At = r.at
	return report, err
}

func handleReview(mux *http.ServeMux, report func(context.Context, int) (review.Report, error)) {
	mux.HandleFunc("GET /review", func(w http.ResponseWriter, r *http.Request) {
		var days int
		switch r.URL.Query().Get("days") {
		case "", "7":
			days = 7
		case "30":
			days = review.MaxDays
		default:
			http.Error(w, "days 只能是 7 或 30", http.StatusBadRequest)
			return
		}
		result, err := report(r.Context(), days)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(result)
	})
}
