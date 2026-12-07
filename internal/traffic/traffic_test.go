package traffic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
	"unicode/utf8"

	monitorsdk "github.com/ads-iscte-rg-ja/monitor-go-sdk"
)

// fakeSDK follows the SDK's queue rules that the tracker mirrors: an ordered
// queue, a record sent at once only when the queue is empty, and, when full,
// the least severe record evicted, the oldest first (or the new one dropped
// if every queued record is more severe).
type fakeSDK struct {
	up      bool
	limit   int
	queue   []string // levels, oldest first
	dropped int64
	err     error // returned by the next Log, if set
}

func (f *fakeSDK) Log(_ context.Context, level, _ string, _ ...monitorsdk.ErrorDetails) error {
	if err := f.err; err != nil {
		f.err = nil
		return err
	}
	if f.up && len(f.queue) == 0 {
		return nil
	}
	if len(f.queue) < f.limit {
		f.queue = append(f.queue, level)
		return nil
	}
	victim := 0
	for i, queued := range f.queue {
		if severity(queued) < severity(f.queue[victim]) {
			victim = i
		}
	}
	f.dropped++
	if severity(f.queue[victim]) > severity(level) {
		return monitorsdk.ErrQueueFull
	}
	f.queue = append(slices.Delete(f.queue, victim, victim+1), level)
	return nil
}

func (f *fakeSDK) Stats() monitorsdk.Stats {
	return monitorsdk.Stats{Queued: len(f.queue), Dropped: f.dropped}
}

// deliver is the SDK's background worker sending the n oldest queued records.
func (f *fakeSDK) deliver(n int) { f.queue = f.queue[min(n, len(f.queue)):] }

var t0 = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

// newTestGenerator starts on the test clock with every rate at 0.
func newTestGenerator(sdk *fakeSDK) (*Generator, *time.Time) {
	clock := t0
	g := NewGenerator(sdk, NewJournal(50), &Events{})
	g.now = func() time.Time { return clock }
	off := Rates{}
	for _, level := range monitorsdk.Levels {
		off[level] = 0
	}
	if err := g.SetRates(off); err != nil {
		panic(err)
	}
	return g, &clock
}

// statuses lists the kept records' statuses, oldest first.
func statuses(g *Generator) []Status {
	rows := g.journal.Rows()
	out := make([]Status, len(rows))
	for i, row := range rows {
		out[len(rows)-1-i] = row.Status
	}
	return out
}

func want(t *testing.T, g *Generator, expected ...Status) {
	t.Helper()
	if got := statuses(g); !slices.Equal(got, expected) {
		t.Fatalf("statuses %v, want %v", got, expected)
	}
}

func TestRecordsTheRemoteStoresAtOnceAreStored(t *testing.T) {
	g, _ := newTestGenerator(&fakeSDK{up: true, limit: 10})
	g.write(context.Background(), monitorsdk.LevelInfo)
	g.write(context.Background(), monitorsdk.LevelError)
	want(t, g, StatusStored, StatusStored)
	if row := g.journal.Rows()[0]; row.StoredAt == nil || !row.StoredAt.Equal(t0) {
		t.Fatalf("stored time %v", row.StoredAt)
	}
}

// The story of the demo: the remote stops, new records wait in the app, and
// they turn green in order once it is back.
func TestRecordsWaitWhileTheRemoteIsDownAndAreStoredInOrder(t *testing.T) {
	sdk := &fakeSDK{up: true, limit: 10}
	g, _ := newTestGenerator(sdk)
	ctx := context.Background()
	g.write(ctx, monitorsdk.LevelInfo)
	sdk.up = false
	for range 3 {
		g.write(ctx, monitorsdk.LevelError)
	}
	want(t, g, StatusStored, StatusQueued, StatusQueued, StatusQueued)
	if snapshot := g.Snapshot(); snapshot.Queued != 3 {
		t.Fatalf("queued %d, want 3", snapshot.Queued)
	}
	sdk.up = true
	sdk.deliver(2)
	g.step(ctx)
	want(t, g, StatusStored, StatusStored, StatusStored, StatusQueued)
	// The queue is not empty, so a new record joins its back...
	g.write(ctx, monitorsdk.LevelWarn)
	want(t, g, StatusStored, StatusStored, StatusStored, StatusQueued, StatusQueued)
	// ...and the worker may deliver everything between two calls.
	sdk.deliver(10)
	g.write(ctx, monitorsdk.LevelWarn)
	want(t, g, StatusStored, StatusStored, StatusStored, StatusStored, StatusStored, StatusStored)
}

func TestAFullQueueDropsTheSameRecordsAsTheSDK(t *testing.T) {
	sdk := &fakeSDK{limit: 2} // the remote is down from the start
	g, _ := newTestGenerator(sdk)
	ctx := context.Background()
	for _, level := range []string{monitorsdk.LevelInfo, monitorsdk.LevelInfo, monitorsdk.LevelError} {
		g.write(ctx, level)
	}
	// The ERROR evicted the oldest INFO.
	want(t, g, StatusDropped, StatusQueued, StatusQueued)
	g.write(ctx, monitorsdk.LevelCritical) // evicts the other INFO
	g.write(ctx, monitorsdk.LevelInfo)     // the queue holds only more severe records: this one goes
	want(t, g, StatusDropped, StatusDropped, StatusQueued, StatusQueued, StatusDropped)
	if snapshot := g.Snapshot(); snapshot.Dropped != 3 || snapshot.Queued != 2 {
		t.Fatalf("dropped %d queued %d, want 3 and 2", snapshot.Dropped, snapshot.Queued)
	}
	sdk.up = true
	sdk.deliver(2)
	g.step(ctx)
	want(t, g, StatusDropped, StatusDropped, StatusStored, StatusStored, StatusDropped)
}

func TestRefusedAndFailedRecords(t *testing.T) {
	sdk := &fakeSDK{up: true, limit: 10}
	g, _ := newTestGenerator(sdk)
	sdk.err = fmt.Errorf("%w: message exceeds 16 KiB", monitorsdk.ErrInvalidRecord)
	g.write(context.Background(), monitorsdk.LevelError)
	sdk.err = context.Canceled
	g.write(context.Background(), monitorsdk.LevelError)
	want(t, g, StatusRefused, StatusFailed)
	if row := g.journal.Rows()[1]; row.Detail == "" {
		t.Fatal("a refused record says why")
	}
}

func TestSetRatesValidatesAndSchedules(t *testing.T) {
	g, clock := newTestGenerator(&fakeSDK{up: true, limit: 10})
	for _, bad := range []Rates{{"DEBUG": 1}, {monitorsdk.LevelError: -1}, {monitorsdk.LevelError: MaxRate + 1}} {
		if err := g.SetRates(bad); err == nil {
			t.Fatalf("%v accepted", bad)
		}
	}
	if err := g.SetRates(Rates{monitorsdk.LevelInfo: 12}); err != nil {
		t.Fatal(err)
	}
	// Switched on: the first record is due at once; the other levels keep theirs.
	if err := g.SetRates(Rates{monitorsdk.LevelError: 60}); err != nil {
		t.Fatal(err)
	}
	if rates := g.Snapshot().Rates; rates[monitorsdk.LevelError] != 60 || rates[monitorsdk.LevelInfo] != 12 {
		t.Fatalf("rates %v", rates)
	}
	if due := g.due(); !slices.Equal(due, []string{monitorsdk.LevelInfo, monitorsdk.LevelError}) {
		t.Fatalf("due %v", due)
	}
	// Changed: the next record comes one new interval from now.
	if err := g.SetRates(Rates{monitorsdk.LevelError: 30}); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(1999 * time.Millisecond)
	if due := g.due(); slices.Contains(due, monitorsdk.LevelError) {
		t.Fatal("ERROR due before its new interval")
	}
	*clock = clock.Add(time.Millisecond)
	if due := g.due(); !slices.Contains(due, monitorsdk.LevelError) {
		t.Fatal("ERROR not due after its new interval")
	}
	// Switched off: never due.
	if err := g.SetRates(Rates{monitorsdk.LevelError: 0, monitorsdk.LevelInfo: 0}); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(time.Hour)
	if due := g.due(); len(due) != 0 {
		t.Fatalf("due %v with every rate at 0", due)
	}
	if wait := g.untilNext(); wait != syncEvery {
		t.Fatalf("wait %s, want %s", wait, syncEvery)
	}
}

// After a slow Log, the generator moves on instead of writing a burst.
func TestAGeneratorThatFellBehindDoesNotBurst(t *testing.T) {
	g, clock := newTestGenerator(&fakeSDK{up: true, limit: 10})
	if err := g.SetRates(Rates{monitorsdk.LevelInfo: 60}); err != nil { // one per second, the first at once
		t.Fatal(err)
	}
	*clock = clock.Add(10 * time.Second)
	if due := g.due(); len(due) != 1 {
		t.Fatalf("due %v, want one INFO", due)
	}
	if due := g.due(); len(due) != 0 {
		t.Fatalf("due again %v at once", due)
	}
	if wait := g.untilNext(); wait != syncEvery {
		t.Fatalf("next record in %s, want the sync interval (the next one is 1 s away)", wait)
	}
}

func TestStepWritesWhatIsDue(t *testing.T) {
	g, _ := newTestGenerator(&fakeSDK{up: true, limit: 10})
	g.SetRates(Rates{monitorsdk.LevelCritical: 6}) //nolint:errcheck // valid
	g.step(context.Background())
	rows := g.journal.Rows()
	if len(rows) != 1 || rows[0].Level != monitorsdk.LevelCritical || rows[0].Status != StatusStored {
		t.Fatalf("rows %+v", rows)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	g.SetRates(Rates{monitorsdk.LevelCritical: 0, monitorsdk.LevelWarn: 6}) //nolint:errcheck // valid
	g.step(canceled)
	if len(g.journal.Rows()) != 1 {
		t.Fatal("a stopping generator wrote a record")
	}
}

func TestSnapshotCarriesTheLastSDKError(t *testing.T) {
	g, _ := newTestGenerator(&fakeSDK{up: true, limit: 10})
	if g.Snapshot().LastError != nil {
		t.Fatal("an error before any happened")
	}
	g.events.now = func() time.Time { return t0 }
	g.events.Record(errors.New("agent unavailable, 3 records queued"))
	last := g.Snapshot().LastError
	if last == nil || last.Message != "agent unavailable, 3 records queued" || !last.At.Equal(t0) {
		t.Fatalf("last error %+v", last)
	}
}

func TestTheJournalKeepsTheLatestRecords(t *testing.T) {
	j := NewJournal(2)
	first := j.Add("INFO", "a", t0)
	j.Add("INFO", "b", t0)
	j.Add("INFO", "c", t0)
	j.Set(first, StatusStored, t0, "") // forgotten: no effect, no panic
	rows := j.Rows()
	if len(rows) != 2 || rows[0].Message != "c" || rows[1].Message != "b" {
		t.Fatalf("rows %+v", rows)
	}
}

// Every sample is a record the remote accepts, so the tracker's assumption
// (the remote never refuses a queued record) holds.
func TestSamplesAreValidRecords(t *testing.T) {
	for _, level := range monitorsdk.Levels {
		for n := range 10 {
			message, details := sample(level, n)
			if message == "" || len(message) > 16384 || !utf8.ValidString(message) || !json.Valid(details.Metadata) {
				t.Fatalf("%s #%d: invalid sample %q %s", level, n, message, details.Metadata)
			}
			stacked := level == monitorsdk.LevelCritical || level == monitorsdk.LevelPanic
			if (details.StackTrace != nil) != stacked {
				t.Fatalf("%s: stack trace %v", level, details.StackTrace != nil)
			}
		}
	}
}
