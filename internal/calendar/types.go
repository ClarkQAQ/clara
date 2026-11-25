// Package calendar manages the personal calendar belonging to one account.
package calendar

import (
	"time"

	"clara-cloud/internal/apperror"
	"clara-cloud/internal/db/entstore"
)

var (
	ErrInvalid  = apperror.New("calendar_invalid", "Invalid calendar parameters")
	ErrNotFound = apperror.New("calendar_entry_not_found", "Calendar entry not found")
	ErrConflict = apperror.New("calendar_changed", "The calendar changed. Reload and try again.")
)

type Kind string

const (
	KindEvent Kind = "event"
	KindTask  Kind = "task"
)

type Scope string

const (
	ScopeRange       Scope = "range"
	ScopeUnscheduled Scope = "unscheduled"
	ScopeCompleted   Scope = "completed"
	ScopeSearch      Scope = "search"
	ScopeTasks       Scope = "tasks"
)

type TaskState string

const (
	TaskOpen      TaskState = "open"
	TaskCompleted TaskState = "completed"
	// TaskOverdue selects incomplete tasks whose deadline has passed.
	TaskOverdue TaskState = "overdue"
)

// EntryData uses Unix milliseconds for instants and YYYY-MM-DD for civil dates.
// A civil event ends before EndDate. Only tasks can omit their schedule.
type EntryData struct {
	Kind         Kind
	Title, Notes string
	// Deprecated: Location is accepted only for checking legacy mutation receipts.
	Location                    string
	StartDate, EndDate, DueDate string
	StartAt, EndAt, DueAt       *int64
}

type Entry struct {
	ID                            string
	Version, CreatedAt, UpdatedAt int64
	CompletedAt                   *int64
	Data                          EntryData
}

type Mutation struct {
	ID      string
	Version int64
}

type ListQuery struct {
	Scope                              Scope
	FromDate, UntilDate, Query, Cursor string
	Kind                               Kind
	TaskState                          TaskState
	Limit                              int
}

type Settings struct {
	Timezone, Today string
	ShowLunar       bool
	Version         int64
}

type Page struct {
	Entries    []Entry
	NextCursor string
	Settings   Settings
}

type Service struct {
	db  *entstore.Store
	now func() time.Time
}

func New(db *entstore.Store) *Service {
	return &Service{db: db, now: time.Now}
}
