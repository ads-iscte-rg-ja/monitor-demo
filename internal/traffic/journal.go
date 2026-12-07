// Package traffic writes the demo's records through the SDK at the rates set
// on the page, and follows what happened to each one.
package traffic

import (
	"slices"
	"sync"
	"time"
)

// Status is where a record is, as far as the app can tell from the SDK.
type Status string

// The statuses a record goes through. A record starts as sending; Log then
// leaves it stored, queued (later stored, or dropped), dropped, refused or failed.
const (
	StatusSending Status = "sending"
	StatusStored  Status = "stored"  // the remote acknowledged it
	StatusQueued  Status = "queued"  // in the SDK's memory queue: the remote is unreachable
	StatusDropped Status = "dropped" // a full queue had no room for it
	StatusRefused Status = "refused" // the record itself is invalid
	StatusFailed  Status = "failed"  // any other error, such as the app stopping
)

// Row is one record, as the page shows it.
type Row struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Level     string    `json:"level"`
	Message   string    `json:"message"`
	Status    Status    `json:"status"`
	// StoredAt is when the app saw the remote's acknowledgement.
	StoredAt *time.Time `json:"stored_at,omitempty"`
	// Detail explains a dropped, refused or failed record.
	Detail string `json:"detail,omitempty"`
}

// Journal keeps the latest records for the page; older ones are forgotten.
type Journal struct {
	mu       sync.Mutex
	capacity int
	rows     []*Row // oldest first
	byID     map[int64]*Row
	lastID   int64
}

// NewJournal keeps the latest capacity records.
func NewJournal(capacity int) *Journal {
	return &Journal{capacity: max(capacity, 1), byID: make(map[int64]*Row)}
}

// Add records a record about to be logged and returns its ID.
func (j *Journal) Add(level, message string, at time.Time) int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.lastID++
	row := &Row{ID: j.lastID, CreatedAt: at, Level: level, Message: message, Status: StatusSending}
	j.rows = append(j.rows, row)
	j.byID[row.ID] = row
	if len(j.rows) > j.capacity {
		delete(j.byID, j.rows[0].ID)
		j.rows = slices.Delete(j.rows, 0, 1)
	}
	return row.ID
}

// Set changes the status of a record, if it is still kept.
func (j *Journal) Set(id int64, status Status, at time.Time, detail string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	row, ok := j.byID[id]
	if !ok {
		return
	}
	row.Status, row.Detail = status, detail
	if status == StatusStored {
		row.StoredAt = &at
	}
}

// Rows returns copies of the kept records, newest first.
func (j *Journal) Rows() []Row {
	j.mu.Lock()
	defer j.mu.Unlock()
	rows := make([]Row, 0, len(j.rows))
	for i := len(j.rows) - 1; i >= 0; i-- {
		rows = append(rows, *j.rows[i])
	}
	return rows
}
