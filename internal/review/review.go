// Package review sums up what was traded over the last days. It only computes.
package review

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Arecardo/xr_crypto/internal/bybit"
)

// MaxDays is how far back History must reach.
const MaxDays = 30

// Close is one closing order. Reason is empty for a manual close.
type Close struct {
	At     time.Time `json:"at"`
	Symbol string    `json:"symbol"`
	Pnl    float64   `json:"pnl"`
	Reason string    `json:"reason"`
}

type Day struct {
	Date      string  `json:"date"`
	Pnl       float64 `json:"pnl"`
	Trades    int     `json:"trades"`
	Opens     int     `json:"opens"` // orders that opened or added
	OverOpens bool    `json:"overOpens"`
}

type Symbol struct {
	Symbol string  `json:"symbol"`
	Pnl    float64 `json:"pnl"`
	Trades int     `json:"trades"`
}

// Report sums up Days calendar days ending with today. Closes is the exception:
// it lists all MaxDays, for showing what happened while the user was away.
type Report struct {
	Days        int       `json:"days"`
	At          time.Time `json:"at"` // when the data was fetched
	Pnl         float64   `json:"pnl"`
	Trades      int       `json:"trades"`
	Wins        int       `json:"wins"`
	Losses      int       `json:"losses"`
	WinRate     *float64  `json:"winRate"`     // nil with no trades
	PayoffRatio *float64  `json:"payoffRatio"` // average win / average loss; nil without both
	WorstLoss   float64   `json:"worstLoss"`
	Fees        float64   `json:"fees"`
	Funding     float64   `json:"funding"` // positive is paid
	ByDay       []Day     `json:"byDay"`   // newest first
	BySymbol    []Symbol  `json:"bySymbol"`
	Closes      []Close   `json:"closes"` // newest first
}

// Since is the first moment of the earliest of the days ending with now, in the
// machine's time zone.
func Since(now time.Time, days int) time.Time {
	y, m, d := now.In(time.Local).Date()
	return time.Date(y, m, d-days+1, 0, 0, 0, 0, time.Local)
}

func parse(what, value string) (float64, error) {
	v, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, fmt.Errorf("%s无法解析: %q", what, value)
	}
	return v, nil
}

func when(value string) (time.Time, error) {
	ms, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("时间无法解析: %q", value)
	}
	return time.UnixMilli(ms), nil
}

func reason(e bybit.Execution) string {
	kind := e.CreateType + " " + e.StopOrderType
	switch {
	case e.ExecType == "BustTrade" || strings.Contains(kind, "Liq"):
		return "强平"
	case strings.Contains(kind, "TrailingStop"):
		return "追踪止损"
	case strings.Contains(kind, "StopLoss"):
		return "止损"
	case strings.Contains(kind, "TakeProfit"):
		return "止盈"
	}
	return ""
}

// Build sums up the history. maxOpens is the daily limit on opening orders, or 0
// for none.
func Build(executions []bybit.Execution, closed []bybit.ClosedPnl, now time.Time, days int, maxOpens float64) (Report, error) {
	r := Report{Days: days, At: now, ByDay: []Day{}, BySymbol: []Symbol{}, Closes: []Close{}}
	since := Since(now, days)
	byDay := map[string]*Day{}
	day := func(t time.Time) *Day {
		date := t.In(time.Local).Format(time.DateOnly)
		if byDay[date] == nil {
			byDay[date] = &Day{Date: date}
		}
		return byDay[date]
	}

	reasons := map[string]string{} // closing order -> why
	opened := map[[2]string]bool{}
	for _, e := range executions {
		at, err := when(e.ExecTime)
		if err != nil {
			return Report{}, err
		}
		if why := reason(e); why != "" {
			reasons[e.OrderID] = why
		}
		if at.Before(since) {
			continue
		}
		fee := 0.0
		if e.ExecFee != "" {
			if fee, err = parse(e.Symbol+" 手续费", e.ExecFee); err != nil {
				return Report{}, err
			}
		}
		if e.ExecType == "Funding" { // a fee, not a trade
			r.Funding += fee
			continue
		}
		r.Fees += fee
		qty, err := parse(e.Symbol+" 成交数量", e.ExecQty)
		if err != nil {
			return Report{}, err
		}
		done, _ := strconv.ParseFloat(e.ClosedSize, 64) // empty means none
		d := day(at)
		if key := [2]string{d.Date, e.OrderID}; qty-done > 1e-9 && !opened[key] {
			opened[key] = true
			d.Opens++
		}
	}

	bySymbol := map[string]*Symbol{}
	var won, lost float64
	for _, c := range closed {
		pnl, err := parse(c.Symbol+" 已平仓盈亏", c.ClosedPnl)
		if err != nil {
			return Report{}, err
		}
		at, err := when(cmp.Or(c.UpdatedTime, c.CreatedTime))
		if err != nil {
			return Report{}, err
		}
		r.Closes = append(r.Closes, Close{At: at, Symbol: c.Symbol, Pnl: pnl, Reason: reasons[c.OrderID]})
		if at.Before(since) {
			continue
		}
		r.Pnl += pnl
		r.Trades++
		switch {
		case pnl > 0:
			r.Wins++
			won += pnl
		case pnl < 0:
			r.Losses++
			lost -= pnl
			r.WorstLoss = min(r.WorstLoss, pnl)
		}
		d := day(at)
		d.Pnl += pnl
		d.Trades++
		s := bySymbol[c.Symbol]
		if s == nil {
			s = &Symbol{Symbol: c.Symbol}
			bySymbol[c.Symbol] = s
		}
		s.Pnl += pnl
		s.Trades++
	}

	if r.Trades > 0 {
		rate := float64(r.Wins) / float64(r.Trades)
		r.WinRate = &rate
	}
	if r.Wins > 0 && r.Losses > 0 {
		ratio := (won / float64(r.Wins)) / (lost / float64(r.Losses))
		r.PayoffRatio = &ratio
	}
	for _, d := range byDay {
		d.OverOpens = maxOpens > 0 && float64(d.Opens) > maxOpens
		r.ByDay = append(r.ByDay, *d)
	}
	slices.SortFunc(r.ByDay, func(a, b Day) int { return strings.Compare(b.Date, a.Date) })
	for _, s := range bySymbol {
		r.BySymbol = append(r.BySymbol, *s)
	}
	slices.SortFunc(r.BySymbol, func(a, b Symbol) int { return cmp.Or(cmp.Compare(a.Pnl, b.Pnl), strings.Compare(a.Symbol, b.Symbol)) })
	slices.SortStableFunc(r.Closes, func(a, b Close) int { return b.At.Compare(a.At) })
	return r, nil
}
