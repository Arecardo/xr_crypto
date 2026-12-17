package web

import (
	"bufio"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Arecardo/xr_crypto/internal/bybit"
	"github.com/Arecardo/xr_crypto/internal/check"
	"github.com/Arecardo/xr_crypto/internal/rules"
)

func fresh(now time.Time) AccountView {
	return AccountView{Configured: true,
		Wallet:    Section[bybit.Wallet]{Data: bybit.Wallet{TotalEquity: "1000"}, UpdatedAt: now},
		Positions: Section[[]bybit.Position]{UpdatedAt: now},
		Orders:    Section[[]bybit.Order]{UpdatedAt: now},
		Trades:    Section[Trades]{Data: Trades{Since: startOfDay(now)}, UpdatedAt: now},
	}
}

func statuses(t *testing.T, v AccountView, now time.Time) map[string]int {
	t.Helper()
	report := Checks(&rules.Store{Path: filepath.Join(t.TempDir(), "r.json")}, v, now)
	if report.Error != "" {
		t.Fatal(report.Error)
	}
	n := map[string]int{}
	for _, r := range report.Results {
		n[r.Status]++
	}
	return n
}

func TestChecksNeedCurrentData(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)
	if n := statuses(t, fresh(now), now); n[check.OK] != 7 {
		t.Errorf("fresh = %v", n)
	}
	if n := statuses(t, AccountView{}, now); n[check.Unknown] != 7 {
		t.Errorf("no key = %v", n)
	}
	if n := statuses(t, fresh(now), now.Add(2*time.Minute)); n[check.Unknown] != 7 {
		t.Errorf("stale = %v", n)
	}
	v := fresh(now)
	v.Trades.Error = "boom"
	if n := statuses(t, v, now); n[check.Unknown] != 3 || n[check.OK] != 4 {
		t.Errorf("trades failed = %v", n)
	}
	// Just after midnight yesterday's trades are still cached.
	late := time.Date(2026, 12, 18, 23, 59, 50, 0, time.Local)
	if n := statuses(t, fresh(late), late.Add(20*time.Second)); n[check.Unknown] != 3 {
		t.Errorf("new day = %v", n)
	}
}

func TestEventsCarryChecks(t *testing.T) {
	resp := get(t, testServer(t).URL+"/events", "localhost:8080")
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(line, `"checks":{`) || !strings.Contains(line, `"id":"stop_required"`) {
		t.Errorf("event = %s", line)
	}
}
