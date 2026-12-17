package check

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/Arecardo/xr_crypto/internal/bybit"
)

const epsilon = 1e-8

type stop struct{ price, qty float64 }

type held struct {
	name              string
	long              bool
	size, avg, mark   float64
	liq               float64 // 0 means none
	stops             []stop  // nearest to the mark price first
	covered           float64 // size the stops would close
	trailing, hasStop bool
}

// holdings reads each position together with the orders that would stop it out.
func holdings(r *Result, in Input) []held {
	var out []held
	for _, p := range in.Positions {
		h := held{long: p.Side == "Buy"}
		h.name = legName(p.Symbol, h.long)
		size, ok1 := num(p.Size)
		avg, ok2 := num(p.AvgPrice)
		mark, ok3 := num(p.MarkPrice)
		if !ok1 || !ok2 || !ok3 || (p.Side != "Buy" && p.Side != "Sell") {
			r.unknown("%s: 持仓数据无法解析", h.name)
			continue
		}
		h.size, h.avg, h.mark = size, avg, mark
		h.liq, _ = num(p.LiqPrice)
		if v, ok := num(p.StopLoss); ok && v > 0 {
			h.stops = append(h.stops, stop{v, size})
		}
		trailing, _ := num(p.TrailingStop)
		h.trailing = trailing > 0
		for _, o := range in.Orders {
			if o.Symbol == p.Symbol {
				if s, ok := stopFrom(o, h); ok {
					h.stops = append(h.stops, s)
				}
			}
		}
		slices.SortStableFunc(h.stops, func(a, b stop) int {
			return cmp.Compare(math.Abs(a.price-h.mark), math.Abs(b.price-h.mark))
		})
		for _, s := range h.stops {
			h.covered = math.Min(h.size, h.covered+s.qty)
		}
		h.hasStop = h.trailing || len(h.stops) > 0
		out = append(out, h)
	}
	return out
}

// stopFrom reports whether o closes h after the price has moved against it.
func stopFrom(o bybit.Order, h held) (stop, bool) {
	closing := "Buy"
	if h.long {
		closing = "Sell"
	}
	trigger, _ := num(o.TriggerPrice)
	lossSide := trigger > h.mark
	if h.long {
		lossSide = trigger < h.mark
	}
	switch {
	case o.Side != closing, trigger <= 0, !lossSide:
		return stop{}, false
	case strings.Contains(o.StopOrderType, "TakeProfit"), o.StopOrderType == "TrailingStop":
		return stop{}, false
	case !o.ReduceOnly && !strings.Contains(o.StopOrderType, "StopLoss"):
		return stop{}, false
	}
	qty, _ := num(o.Qty)
	if qty == 0 { // the whole position
		qty = h.size
	}
	return stop{trigger, qty}, true
}

func leverage(r *Result, limit float64, in Input) {
	for _, p := range in.Positions {
		name := legName(p.Symbol, p.Side == "Buy")
		if v, ok := num(p.Leverage); !ok {
			r.unknown("%s: 杠杆数据无法解析", name)
		} else if v > limit+epsilon {
			r.violate("%s杠杆 %g 倍", name, v)
		}
	}
}

func stopRequired(r *Result, _ float64, in Input) {
	for _, h := range holdings(r, in) {
		switch {
		case !h.hasStop:
			r.violate("%s没有止损", h.name)
		case !h.trailing && h.covered < h.size-epsilon:
			r.violate("%s止损只覆盖 %g/%g", h.name, h.covered, h.size)
		}
	}
}

func lossPerTrade(r *Result, percent float64, in Input) {
	equity, ok := num(in.Equity)
	if !ok || equity <= 0 {
		r.unknown("账户权益数据不可用")
		return
	}
	limit := equity * percent / 100
	for _, h := range holdings(r, in) {
		loss, left := 0.0, h.size
		for _, s := range h.stops {
			qty := math.Min(left, s.qty)
			against := h.avg - s.price
			if !h.long {
				against = -against
			}
			loss += qty * math.Max(0, against)
			left -= qty
		}
		switch {
		case loss > limit+epsilon:
			r.violate("%s止损时亏损约 %.2f,上限 %.2f", h.name, loss, limit)
		case left <= epsilon:
		case h.trailing:
			r.unknown("%s只有追踪止损覆盖,无法估算亏损", h.name)
		default:
			r.unknown("%s止损没有覆盖整个持仓,亏损没有上限", h.name)
		}
	}
}

func stopBeforeLiq(r *Result, _ float64, in Input) {
	for _, h := range holdings(r, in) {
		if h.liq <= 0 { // no liquidation price: nothing to reach first
			continue
		}
		late := false
		for _, s := range h.stops {
			if (h.long && s.price <= h.liq) || (!h.long && s.price >= h.liq) {
				r.violate("%s止损价 %g 在强平价 %g 之后", h.name, s.price, h.liq)
				late = true
				break
			}
		}
		switch {
		case late:
		case len(h.stops) == 0:
			r.unknown("%s没有固定止损价,无法与强平价比较", h.name)
		case h.covered < h.size-epsilon:
			r.unknown("%s有一部分持仓没有固定止损价", h.name)
		}
	}
}
