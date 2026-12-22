package check

import (
	"cmp"
	"math"
	"slices"
	"strconv"
)

type leg struct {
	symbol string
	long   bool
}

// move is what one order did to one leg, its fills added together.
type move struct {
	leg
	order      string
	open       bool
	qty, value float64
	at         int64
}

// moves splits today's fills into what each order opened and closed, newest first.
func moves(r *Result, in Input) []move {
	type key struct {
		leg
		order string
		open  bool
	}
	byKey := map[key]*move{}
	var out []*move
	for _, e := range in.Executions {
		if e.ExecType == "Funding" { // a fee, not a trade
			continue
		}
		qty, ok1 := num(e.ExecQty)
		price, ok2 := num(e.ExecPrice)
		at, err := strconv.ParseInt(e.ExecTime, 10, 64)
		closed, _ := num(e.ClosedSize) // empty means none
		if !ok1 || !ok2 || err != nil || (e.Side != "Buy" && e.Side != "Sell") {
			r.unknown("%s: 成交记录无法解析", e.Symbol)
			continue
		}
		add := func(k key, qty float64) {
			if qty <= epsilon {
				return
			}
			m := byKey[k]
			if m == nil {
				m = &move{leg: k.leg, order: k.order, open: k.open}
				byKey[k] = m
				out = append(out, m)
			}
			m.qty += qty
			m.value += qty * price
			m.at = max(m.at, at)
		}
		buy := e.Side == "Buy"
		add(key{leg{e.Symbol, !buy}, e.OrderID, false}, closed) // buying closes a short
		add(key{leg{e.Symbol, buy}, e.OrderID, true}, qty-closed)
	}
	sorted := make([]move, len(out))
	for i, m := range out {
		sorted[i] = *m
	}
	slices.SortStableFunc(sorted, func(a, b move) int { return cmp.Compare(b.at, a.at) })
	return sorted
}

func opensPerDay(r *Result, limit float64, in Input) {
	opened := map[string]bool{}
	for _, m := range moves(r, in) {
		if m.open {
			opened[m.order] = true
		}
	}
	switch n := len(opened); {
	case float64(n) > limit:
		r.violate("今天开仓 %d 次,上限 %g 次", n, limit)
	case r.Status == OK:
		r.note("今天开仓 %d 次", n)
	}
}

func dailyLoss(r *Result, percent float64, in Input) {
	equity, ok := num(in.Equity)
	if !ok || equity <= 0 {
		r.unknown("账户权益数据不可用")
		return
	}
	// Gains on open positions never offset a loss: they may be gone tomorrow.
	var realised, floating float64
	for _, c := range in.ClosedPnl {
		v, ok := num(c.ClosedPnl)
		if !ok {
			r.unknown("%s: 已平仓盈亏无法解析", c.Symbol)
			return
		}
		realised += v
	}
	for _, p := range in.Positions {
		v, ok := num(p.UnrealisedPnl)
		if !ok {
			r.unknown("%s: 浮动盈亏无法解析", p.Symbol)
			return
		}
		floating += math.Min(0, v)
	}
	total, limit := realised+floating, equity*percent/100
	text := "当天盈亏 %.2f(已实现 %.2f,浮亏 %.2f,浮盈不抵扣),亏损上限 %.2f"
	if -total >= limit-epsilon {
		r.violate(text, total, realised, floating, limit)
		return
	}
	r.note(text, total, realised, floating, limit)
}

// noAddLosing walks each leg backwards from the current position to find the
// average entry price that stood when today's orders added to it.
func noAddLosing(r *Result, _ float64, in Input) {
	type state struct {
		size, avg float64 // avg NaN means unknown
		broken    bool
	}
	states := map[leg]*state{}
	for _, p := range in.Positions {
		size, ok1 := num(p.Size)
		avg, ok2 := num(p.AvgPrice)
		l := leg{p.Symbol, p.Side == "Buy"}
		if !ok1 || !ok2 {
			r.unknown("%s: 持仓数据无法解析", legName(l.symbol, l.long))
			states[l] = &state{broken: true}
			continue
		}
		states[l] = &state{size: size, avg: avg}
	}
	entry := map[string]float64{} // closing order -> average entry it closed
	for _, c := range in.ClosedPnl {
		if v, ok := num(c.AvgEntryPrice); ok && v > 0 {
			entry[c.OrderID] = v
		}
	}
	for _, m := range moves(r, in) {
		s := states[m.leg]
		if s == nil {
			s = &state{avg: math.NaN()}
			states[m.leg] = s
		}
		if s.broken {
			continue
		}
		name := legName(m.symbol, m.long)
		if !m.open { // closing leaves the average as it was
			if s.size <= epsilon {
				if v, ok := entry[m.order]; ok {
					s.avg = v
				} else {
					s.avg = math.NaN()
				}
			}
			s.size += m.qty
			continue
		}
		before := s.size - m.qty
		switch {
		case before < -epsilon:
			r.unknown("%s: 今天的成交与当前持仓对不上", name)
			s.broken = true
			continue
		case before <= epsilon: // opened from nothing
			s.size, s.avg = 0, math.NaN()
			continue
		case math.IsNaN(s.avg):
			r.unknown("%s: 缺少开仓均价,无法判断", name)
			s.broken = true
			continue
		}
		price := m.value / m.qty
		avg := (s.avg*s.size - m.value) / before
		against := avg - price
		if !m.long {
			against = -against
		}
		if against > avg*1e-9 {
			r.violate("%s在 %g 加仓,当时均价 %g,处于亏损", name, round(price), round(avg))
		}
		s.size, s.avg = before, avg
	}
}

func round(v float64) float64 { return math.Round(v*1e6) / 1e6 }
