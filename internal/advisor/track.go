package advisor

import (
	"context"
	"log"
	"slices"
	"strconv"
	"time"
)

// Track is what happened after one suggestion. Changes are fractions of Price.
type Track struct {
	Price float64 `json:"price"`
	// Exposure is what following the suggestion does compared with doing nothing:
	// +1 more long, -1 more short, 0 the same. Nil when the side is unknown.
	Exposure  *int     `json:"exposure"`
	Change6h  *float64 `json:"change6h"`
	Change24h *float64 `json:"change24h"`
}

// tracks records the starting point of each item, in the same order.
func tracks(items []Item, s Snapshot) []Track {
	out := make([]Track, len(items))
	for i, item := range items {
		for _, m := range s.Markets {
			if m.Ticker.Symbol == item.Symbol {
				out[i].Price, _ = strconv.ParseFloat(m.Ticker.LastPrice, 64)
			}
		}
		out[i].Exposure = exposure(item, s)
	}
	return out
}

func exposure(item Item, s Snapshot) *int {
	of := func(v int) *int { return &v }
	switch item.Action {
	case "开多":
		return of(1)
	case "开空":
		return of(-1)
	case "持有", "观望":
		return of(0)
	}
	side := 0
	for _, p := range s.Positions {
		if p.Symbol != item.Symbol {
			continue
		}
		v := 1
		if p.Side == "Sell" {
			v = -1
		}
		if side != 0 && side != v { // hedged both ways: the item does not say which
			return nil
		}
		side = v
	}
	if side == 0 {
		return nil
	}
	if item.Action == "加仓" {
		return of(side)
	}
	return of(-side)
}

// backfill fills in the prices that have become known. Only Tick calls it.
func (a *Advisor) backfill(ctx context.Context, now time.Time) {
	if a.cfg.PriceAt == nil {
		return
	}
	a.mu.Lock()
	records := slices.Clone(a.records)
	a.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, a.backfillFor)
	defer cancel()
	failed := map[string]bool{} // asked again on the next check, not once per record
	changed := false
	for i, r := range records {
		updated := slices.Clone(r.Tracks) // View shares the old slice
		for j := range updated {
			t := &updated[j]
			if t.Price == 0 || j >= len(r.Items) {
				continue
			}
			for _, h := range []struct {
				after time.Duration
				into  **float64
			}{{6 * time.Hour, &t.Change6h}, {24 * time.Hour, &t.Change24h}} {
				when := r.At.Add(h.after)
				if *h.into != nil || now.Before(when.Add(time.Minute)) || failed[r.Items[j].Symbol] || ctx.Err() != nil {
					continue
				}
				price, err := a.cfg.PriceAt(ctx, r.Items[j].Symbol, when)
				if err != nil {
					failed[r.Items[j].Symbol] = true
					if msg := err.Error(); msg != a.trackErr {
						a.trackErr = msg
						log.Printf("回填价格失败: %s", msg)
					}
					continue
				}
				change := (price - t.Price) / t.Price
				*h.into, changed = &change, true
			}
		}
		records[i].Tracks = updated
	}
	if !changed {
		return
	}
	a.mu.Lock()
	a.records = records
	saved := slices.Clone(records)
	a.mu.Unlock()
	if err := a.save(saved); err != nil {
		a.fail(err)
	}
}
