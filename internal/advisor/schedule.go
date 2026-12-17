package advisor

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Slot is a local time of day.
type Slot struct{ Hour, Minute int }

// ParseTimes reads "08:00,14:00,20:00".
func ParseTimes(s string) ([]Slot, error) {
	var slots []Slot
	for _, part := range strings.Split(s, ",") {
		t, err := time.Parse("15:04", strings.TrimSpace(part))
		if err != nil {
			return nil, fmt.Errorf("时间格式应为 HH:MM: %q", part)
		}
		slots = append(slots, Slot{t.Hour(), t.Minute()})
	}
	slices.SortFunc(slots, func(a, b Slot) int { return cmp.Or(a.Hour-b.Hour, a.Minute-b.Minute) })
	return slots, nil
}

func around(now time.Time, slots []Slot) []time.Time {
	var all []time.Time
	for day := -1; day <= 1; day++ {
		for _, s := range slots {
			all = append(all, time.Date(now.Year(), now.Month(), now.Day()+day, s.Hour, s.Minute, 0, 0, now.Location()))
		}
	}
	return all
}

// LastSlot is the latest scheduled moment not after now.
func LastSlot(now time.Time, slots []Slot) (last time.Time) {
	for _, t := range around(now, slots) {
		if !t.After(now) {
			last = t
		}
	}
	return last
}

// NextSlot is the first scheduled moment after now.
func NextSlot(now time.Time, slots []Slot) time.Time {
	for _, t := range around(now, slots) {
		if t.After(now) {
			return t
		}
	}
	return time.Time{}
}
