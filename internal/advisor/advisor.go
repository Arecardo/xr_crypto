package advisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	keep        = 90
	maxAttempts = 3 // paid calls per slot
	retryAfter  = 10 * time.Minute
	checkEvery  = 30 * time.Second
	betweenAsks = time.Minute      // a double click must not be billed twice
	backfillFor = 15 * time.Second // per check, so a hung network cannot stall suggestions
)

type (
	// Analyst turns a snapshot into advice and reports the model that answered.
	Analyst func(context.Context, Snapshot) (Advice, string, error)
	Gather  func(context.Context) (Snapshot, error)
)

type Config struct {
	Times   []Slot
	Path    string
	Gather  Gather
	Analyst Analyst
	PriceAt func(ctx context.Context, symbol string, at time.Time) (float64, error) // nil means no tracking
	Now     func() time.Time                                                        // nil means time.Now
}

type View struct {
	Records []Record  `json:"records"` // newest first
	Error   string    `json:"error"`
	Running bool      `json:"running"`
	Next    time.Time `json:"next"`
}

type Advisor struct {
	cfg Config

	// Only Tick touches these.
	slot, tried time.Time
	attempts    int
	trackErr    string

	requests chan struct{} // holds the button click waiting for Run
	cooldown time.Duration
	// backfillFor bounds one pass over the old prices.
	backfillFor time.Duration

	mu          sync.Mutex
	records     []Record
	err         string
	running     bool
	pending     bool      // a click not yet served
	requestedAt time.Time // when it was made
	lastCall    time.Time // the latest paid call
	answeredAt  time.Time // when the latest suggestion arrived
}

func New(cfg Config) *Advisor {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	a := &Advisor{cfg: cfg, requests: make(chan struct{}, 1), cooldown: betweenAsks, backfillFor: backfillFor}
	a.load()
	return a
}

// load never lets a later save destroy a history it could not read.
func (a *Advisor) load() {
	data, err := os.ReadFile(a.cfg.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		a.err, a.cfg.Path = "读取历史记录失败,本次不保存: "+err.Error(), ""
		return
	}
	if err := json.Unmarshal(data, &a.records); err != nil {
		a.records = nil
		backup := fmt.Sprintf("%s.corrupt-%d", a.cfg.Path, time.Now().Unix())
		if rerr := os.Rename(a.cfg.Path, backup); rerr != nil {
			a.err, a.cfg.Path = "历史记录损坏且无法备份,本次不保存: "+rerr.Error(), ""
			return
		}
		a.err = "历史记录损坏,已备份到 " + backup
	}
}

func (a *Advisor) save(records []Record) error {
	if a.cfg.Path == "" {
		return nil
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(a.cfg.Path), 0o700); err != nil {
		return err
	}
	tmp := a.cfg.Path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, a.cfg.Path)
}

func (a *Advisor) View() View {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := View{Records: slices.Clone(a.records), Error: a.err, Running: a.running || a.pending, Next: NextSlot(a.cfg.Now(), a.cfg.Times)}
	slices.Reverse(v.Records)
	return v
}

// Request asks Run for a suggestion now, whatever the schedule says.
func (a *Advisor) Request() error {
	now := a.cfg.Now().Round(0)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.running || a.pending {
		return errors.New("正在生成中")
	}
	if wait := a.cooldown - now.Sub(a.lastCall); !a.lastCall.IsZero() && wait > 0 {
		return fmt.Errorf("刚生成过,请 %d 秒后再试", int(wait.Seconds())+1)
	}
	a.pending, a.requestedAt = true, now
	a.requests <- struct{}{} // never blocks: pending allows only one
	return nil
}

// Run checks the schedule until ctx is done. Polling the wall clock also covers
// a machine that slept through a slot.
func (a *Advisor) Run(ctx context.Context) {
	t := time.NewTicker(checkEvery)
	defer t.Stop()
	for {
		a.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.requests:
			a.serve(ctx)
		}
	}
}

// serve answers one Request. It leaves the slot's retry count alone.
func (a *Advisor) serve(ctx context.Context) {
	defer func() {
		a.mu.Lock()
		a.pending = false
		a.mu.Unlock()
	}()
	a.mu.Lock()
	// A suggestion that arrived since the click already answers it.
	covered := !a.answeredAt.IsZero() && !a.answeredAt.Before(a.requestedAt)
	a.mu.Unlock()
	if covered {
		return
	}
	snapshot, err := a.cfg.Gather(ctx)
	if errors.Is(err, ErrNotReady) {
		err = errors.New("账户数据尚未就绪,请稍后再试")
	}
	if err != nil {
		a.fail(err)
		return
	}
	a.analyse(ctx, a.cfg.Now().Round(0), snapshot, true)
}

// Tick generates advice if the latest slot has none. Not safe for concurrent use.
func (a *Advisor) Tick(ctx context.Context) {
	now := a.cfg.Now().Round(0) // wall clock: the monotonic one stops during sleep
	a.backfill(ctx, now)
	slot := LastSlot(now, a.cfg.Times)
	a.mu.Lock()
	done := len(a.records) > 0 && !a.records[len(a.records)-1].At.Before(slot)
	a.mu.Unlock()
	if done {
		return
	}
	if !slot.Equal(a.slot) {
		a.slot, a.attempts, a.tried = slot, 0, time.Time{}
	}
	if a.attempts >= maxAttempts || (a.attempts > 0 && now.Sub(a.tried) < retryAfter) {
		return
	}

	// From here a click would pay for the same thing twice.
	a.setRunning(true)
	defer a.setRunning(false)
	snapshot, err := a.cfg.Gather(ctx)
	if errors.Is(err, ErrNotReady) {
		return
	}
	if err != nil {
		a.fail(err)
		return
	}

	a.attempts, a.tried = a.attempts+1, now
	a.analyse(ctx, now, snapshot, false)
}

// analyse makes the paid call and keeps the answer.
func (a *Advisor) analyse(ctx context.Context, now time.Time, snapshot Snapshot, manual bool) {
	a.mu.Lock()
	a.lastCall = now
	a.mu.Unlock()
	a.setRunning(true)
	defer a.setRunning(false)
	advice, model, err := a.cfg.Analyst(ctx, snapshot)
	if err != nil {
		a.fail(err)
		return
	}

	a.mu.Lock()
	a.records = append(a.records, Record{At: now, Model: model, Manual: manual, Advice: advice, Tracks: tracks(advice.Items, snapshot)})
	if len(a.records) > keep {
		a.records = a.records[len(a.records)-keep:]
	}
	records := slices.Clone(a.records)
	a.err = ""
	a.answeredAt = a.cfg.Now().Round(0)
	a.mu.Unlock()
	if err := a.save(records); err != nil {
		a.fail(fmt.Errorf("保存建议失败: %w", err))
	}
}

func (a *Advisor) fail(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != err.Error() {
		log.Printf("AI 建议: %v", err)
	}
	a.err = err.Error()
}

func (a *Advisor) setRunning(v bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.running = v
}
