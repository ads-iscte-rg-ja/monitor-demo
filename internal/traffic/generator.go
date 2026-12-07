package traffic

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"time"

	monitorsdk "github.com/ads-iscte-rg-ja/monitor-go-sdk"
)

// MaxRate is the most records per minute of one level.
const MaxRate = 600

// syncEvery is how often the generator catches up with the SDK's queue when no
// record is due, so rows turn green soon after the remote returns.
const syncEvery = 500 * time.Millisecond

// Monitor is the SDK client as the generator uses it.
type Monitor interface {
	Log(ctx context.Context, level, message string, details ...monitorsdk.ErrorDetails) error
	Stats() monitorsdk.Stats
}

// Rates are records per minute, by level.
type Rates map[string]int

// DefaultRates start with the routine logs only; the errors are switched
// on from the page.
func DefaultRates() Rates {
	rates := Rates{}
	for _, level := range monitorsdk.Levels {
		rates[level] = 0
	}
	rates[monitorsdk.LevelInfo] = 12
	return rates
}

// Snapshot is what the page shows.
type Snapshot struct {
	Rates     Rates  `json:"rates"`
	Queued    int    `json:"queued"`
	Dropped   int64  `json:"dropped"`
	LastError *Event `json:"last_error,omitempty"`
	Rows      []Row  `json:"rows"`
}

// Generator writes records at the configured rates, one at a time, and follows
// what the SDK did with each. Its mutex is never held while calling the SDK.
type Generator struct {
	monitor Monitor
	journal *Journal
	events  *Events
	now     func() time.Time
	tracker tracker // used by Run's goroutine only
	written int     // used by Run's goroutine only
	wake    chan struct{}

	mu    sync.Mutex
	rates Rates
	next  map[string]time.Time // when each level with a rate writes next
	stats monitorsdk.Stats     // the latest counts seen by Run
}

// NewGenerator writes through monitor, keeps the records in journal and reads
// the SDK's background errors from events.
func NewGenerator(monitor Monitor, journal *Journal, events *Events) *Generator {
	g := &Generator{
		monitor: monitor, journal: journal, events: events, now: time.Now, wake: make(chan struct{}, 1),
		rates: Rates{}, next: map[string]time.Time{},
	}
	g.tracker = tracker{journal: journal, now: func() time.Time { return g.now() }}
	_ = g.SetRates(DefaultRates())
	return g
}

// SetRates changes the rates of the levels given; the others keep theirs. A
// level switched on writes its first record at once.
func (g *Generator) SetRates(rates Rates) error {
	for level, rate := range rates {
		if !known(level) {
			return fmt.Errorf("unknown level %q", level)
		}
		if rate < 0 || rate > MaxRate {
			return fmt.Errorf("%s: rate must be 0 to %d records per minute", level, MaxRate)
		}
	}
	g.mu.Lock()
	now := g.now()
	for level, rate := range rates {
		switch previous := g.rates[level]; {
		case rate == 0:
			delete(g.next, level)
		case previous == 0:
			g.next[level] = now
		case rate != previous:
			g.next[level] = now.Add(interval(rate))
		}
		g.rates[level] = rate
	}
	g.mu.Unlock()
	select {
	case g.wake <- struct{}{}:
	default:
	}
	return nil
}

// Snapshot returns the rates, the SDK's latest counts and the kept records.
func (g *Generator) Snapshot() Snapshot {
	g.mu.Lock()
	snapshot := Snapshot{Rates: maps.Clone(g.rates), Queued: g.stats.Queued, Dropped: g.stats.Dropped}
	g.mu.Unlock()
	snapshot.LastError = g.events.Last()
	snapshot.Rows = g.journal.Rows()
	return snapshot
}

// Run writes the records when they are due and follows the SDK's queue, until
// ctx ends.
func (g *Generator) Run(ctx context.Context) {
	for ctx.Err() == nil {
		timer := time.NewTimer(g.step(ctx))
		select {
		case <-ctx.Done():
		case <-g.wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// step writes every record now due, catches up with the SDK's queue and
// returns how long to wait before the next step.
func (g *Generator) step(ctx context.Context) time.Duration {
	for _, level := range g.due() {
		if ctx.Err() != nil {
			break
		}
		g.write(ctx, level)
	}
	stats := g.monitor.Stats()
	g.tracker.sync(stats)
	g.record(stats)
	return g.untilNext()
}

// write logs one record of level and accounts for what the SDK did with it.
func (g *Generator) write(ctx context.Context, level string) {
	g.written++
	message, details := sample(level, g.written)
	id := g.journal.Add(level, message, g.now())
	g.tracker.sync(g.monitor.Stats())
	err := g.monitor.Log(ctx, level, message, details)
	after := g.monitor.Stats()
	g.tracker.logged(id, severity(level), err, after)
	g.record(after)
}

// due returns the levels whose next record is due, in order of severity, and
// schedules the following one. A generator that fell behind (a slow Log) does
// not burst to catch up.
func (g *Generator) due() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	var levels []string
	for _, level := range monitorsdk.Levels {
		next, ok := g.next[level]
		if !ok || next.After(now) {
			continue
		}
		levels = append(levels, level)
		step := interval(g.rates[level])
		if next = next.Add(step); next.Before(now) {
			next = now.Add(step)
		}
		g.next[level] = next
	}
	return levels
}

// untilNext is the time until the next record is due, at most syncEvery.
func (g *Generator) untilNext() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	wait := syncEvery
	now := g.now()
	for _, next := range g.next {
		wait = min(wait, max(next.Sub(now), time.Millisecond))
	}
	return wait
}

func (g *Generator) record(stats monitorsdk.Stats) {
	g.mu.Lock()
	g.stats = stats
	g.mu.Unlock()
}

func interval(rate int) time.Duration { return time.Minute / time.Duration(rate) }

func known(level string) bool {
	for _, candidate := range monitorsdk.Levels {
		if candidate == level {
			return true
		}
	}
	return false
}

// Event is an error the SDK reported in the background.
type Event struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}

// Events keeps the SDK's latest background error (monitorsdk.Config.OnError).
// Record runs inside the SDK, under its lock: it only stores the error.
type Events struct {
	mu   sync.Mutex
	last *Event
	now  func() time.Time
}

// Record is the client's OnError.
func (e *Events) Record(err error) {
	now := time.Now
	if e.now != nil {
		now = e.now
	}
	e.mu.Lock()
	e.last = &Event{At: now(), Message: err.Error()}
	e.mu.Unlock()
}

// Last returns the latest error, or nil.
func (e *Events) Last() *Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.last == nil {
		return nil
	}
	last := *e.last
	return &last
}
