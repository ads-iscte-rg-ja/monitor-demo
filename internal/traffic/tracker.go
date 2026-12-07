package traffic

import (
	"errors"
	"slices"
	"time"

	monitorsdk "github.com/ads-iscte-rg-ja/monitor-go-sdk"
)

// tracker mirrors the SDK's memory queue from the counts that Stats gives:
// the SDK has no per-record receipt (ADR-0025). The SDK keeps its queue in
// order, sends a record at once only when the queue is empty, and, when the
// queue is full, evicts the least severe record, the oldest first. Mirroring
// those rules is exact while a single goroutine calls Log and the remote never
// refuses a queued record, which is how the generator works.
type tracker struct {
	journal *Journal
	now     func() time.Time
	waiting []waiting // the mirror of the SDK's queue, oldest first
	dropped int64     // the SDK's drop count already accounted for
}

type waiting struct {
	id       int64
	severity int
}

// sync catches up with the SDK's counts: whatever left the queue reached the
// remote, oldest first.
func (t *tracker) sync(stats monitorsdk.Stats) {
	for len(t.waiting) > stats.Queued {
		t.journal.Set(t.waiting[0].id, StatusStored, t.now(), "")
		t.waiting = slices.Delete(t.waiting, 0, 1)
	}
	t.dropped = max(t.dropped, stats.Dropped)
}

// logged accounts for what Log did with record id, from its error and the
// SDK's counts right after it. sync must have run with the counts from just
// before the call.
func (t *tracker) logged(id int64, severity int, err error, after monitorsdk.Stats) {
	switch {
	case errors.Is(err, monitorsdk.ErrQueueFull):
		t.journal.Set(id, StatusDropped, t.now(), "the full queue holds only more severe records")
		t.dropped++
	case errors.Is(err, monitorsdk.ErrInvalidRecord):
		t.journal.Set(id, StatusRefused, t.now(), err.Error())
	case err != nil:
		t.journal.Set(id, StatusFailed, t.now(), err.Error())
	default:
		if after.Dropped > t.dropped {
			t.evict() // the queue was full: the SDK made room for this record
			t.dropped++
		}
		// Sent at once or queued: either way it joined the back of the queue.
		t.waiting = append(t.waiting, waiting{id: id, severity: severity})
	}
	t.sync(after)
	if n := len(t.waiting); n > 0 && t.waiting[n-1].id == id {
		t.journal.Set(id, StatusQueued, t.now(), "")
	}
}

// evict drops the record the SDK evicts from a full queue: the least severe,
// the oldest first.
func (t *tracker) evict() {
	if len(t.waiting) == 0 {
		return
	}
	victim := 0
	for i, w := range t.waiting {
		if w.severity < t.waiting[victim].severity {
			victim = i
		}
	}
	t.journal.Set(t.waiting[victim].id, StatusDropped, t.now(), "evicted from the full queue for a more severe record")
	t.waiting = slices.Delete(t.waiting, victim, victim+1)
}
