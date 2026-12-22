package advisor

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// manual does what Run does with a waiting request.
func (a *Advisor) manual(ctx context.Context) {
	<-a.requests
	a.serve(ctx)
}

func TestRequestGeneratesBetweenSlots(t *testing.T) {
	h := newHarness(t)
	a := h.new()
	a.Tick(context.Background()) // the 08:00 suggestion
	h.now = at(17, 10, 0)
	if err := a.Request(); err != nil {
		t.Fatal(err)
	}
	if !a.View().Running {
		t.Error("the page must see the request at once")
	}
	if err := a.Request(); err == nil {
		t.Error("a second click while one is waiting must be refused")
	}
	a.manual(context.Background())
	v := a.View()
	if h.calls != 2 || len(v.Records) != 2 || !v.Records[0].Manual || v.Records[1].Manual || v.Running {
		t.Fatalf("calls = %d view = %+v", h.calls, v)
	}
	h.now = at(17, 14, 0) // the schedule carries on
	a.Tick(context.Background())
	if h.calls != 3 || a.View().Records[0].Manual {
		t.Errorf("calls = %d", h.calls)
	}
}

func TestRequestCooldown(t *testing.T) {
	h := newHarness(t)
	a := h.new()
	a.Tick(context.Background())
	h.now = h.now.Add(30 * time.Second)
	if err := a.Request(); err == nil {
		t.Error("a paid call was 30s ago")
	}
	h.now = h.now.Add(31 * time.Second)
	if err := a.Request(); err != nil {
		t.Error(err)
	}
}

func TestRequestFailureLeavesScheduleAlone(t *testing.T) {
	h := newHarness(t)
	a := h.new()
	h.gatherErr = ErrNotReady
	a.Request()
	a.manual(context.Background())
	if v := a.View(); v.Error == "" || v.Running || h.calls != 0 {
		t.Fatalf("a click must get an answer: %+v", v)
	}
	// Nothing was paid for, so another click is fine at once.
	h.gatherErr, h.analystErr = nil, errors.New("boom")
	if err := a.Request(); err != nil {
		t.Fatal(err)
	}
	a.manual(context.Background())
	if a.View().Error != "boom" {
		t.Errorf("error = %q", a.View().Error)
	}
	h.analystErr = nil
	for range 3 { // the 08:00 slot still has all its attempts
		a.Tick(context.Background())
	}
	if h.calls != 2 || len(a.View().Records) != 1 {
		t.Errorf("calls = %d records = %d", h.calls, len(a.View().Records))
	}
}

func TestRequestSkippedIfScheduleJustCovered(t *testing.T) {
	h := newHarness(t)
	a := h.new()
	a.Request()
	a.Tick(context.Background()) // runs first, as if it had already started
	a.manual(context.Background())
	if h.calls != 1 || a.View().Running {
		t.Errorf("calls = %d", h.calls)
	}
}

func TestRunServesRequests(t *testing.T) {
	var calls atomic.Int32
	a := New(Config{
		Times:  threeSlots,
		Gather: func(context.Context) (Snapshot, error) { return Snapshot{}, nil },
		Analyst: func(context.Context, Snapshot) (Advice, string, error) {
			calls.Add(1)
			return Advice{Summary: "s"}, "m", nil
		},
	})
	a.cooldown = 0
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	wait := func(n int32) {
		for deadline := time.Now().Add(5 * time.Second); calls.Load() < n || a.View().Running; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("calls = %d, want %d", calls.Load(), n)
			}
		}
	}
	wait(1)
	if err := a.Request(); err != nil {
		t.Fatal(err)
	}
	wait(2) // well before the 30s schedule check
}

// A click while the scheduled suggestion is on its way must not be billed again.
func TestRequestDuringScheduledRunIsNotBilledTwice(t *testing.T) {
	for _, phase := range []string{"backfill", "gather"} {
		h := newHarness(t)
		var a *Advisor
		var refused error
		clicked := false
		click := func() {
			if clicked {
				return
			}
			clicked = true
			h.now = h.now.Add(2 * time.Second)
			refused = a.Request()
		}
		cfg := h.new().cfg
		if phase == "gather" {
			cfg.Gather = func(context.Context) (Snapshot, error) { click(); return Snapshot{}, nil }
		} else {
			cfg.PriceAt = func(context.Context, string, time.Time) (float64, error) { click(); return 1, nil }
		}
		a = New(cfg)
		if phase == "backfill" { // an old suggestion waiting for its price
			a.records = []Record{{At: at(15, 9, 0), Advice: Advice{Items: []Item{{Symbol: "ANTUSDT"}}}, Tracks: []Track{{Price: 1}}}}
		}
		a.Tick(context.Background())
		if refused == nil {
			a.manual(context.Background())
		}
		if h.calls != 1 || a.View().Running {
			t.Errorf("%s: paid calls = %d, running %v", phase, h.calls, a.View().Running)
		}
	}
}
