package itinerary

import (
	"time"
	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/expenses"
	"travel-planner/travel-planner-api/internal/places"
)

type ChecklistItem struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

type Input struct {
	ExpenseChanges []expenses.CostChange `json:"expense_changes,omitempty"`
	RequestKey     string                `json:"-"`
	ActorID        int64                 `json:"-"`
	Title          string                `json:"title"`
	StartsAt       time.Time             `json:"starts_at"`
	EndsAt         time.Time             `json:"ends_at"`
	TimeZone       string                `json:"time_zone"`
	Notes          string                `json:"notes"`
	PlaceID        *int64                `json:"place_id"`
	Category       *string               `json:"category,omitempty"`
	Checklist      *[]ChecklistItem      `json:"checklist,omitempty"`
	// Version is the one the editor read; updates with any other version are rejected.
	Version int64 `json:"version,omitempty"`
	// MoveActivities are the other activities to move in the same save, so nothing overlaps.
	MoveActivities []ActivityMove `json:"move_activities,omitempty"`
}

// ActivityMove gives another activity a new start; it keeps its length.
type ActivityMove struct {
	ID       int64     `json:"id"`
	Version  int64     `json:"version"`
	StartsAt time.Time `json:"starts_at"`
}

// ScheduleConflict is an activity in the way of a save, and where it would move to.
type ScheduleConflict struct {
	ID          int64     `json:"id"`
	Title       string    `json:"title"`
	Version     int64     `json:"version"`
	StartsAt    time.Time `json:"starts_at"`
	EndsAt      time.Time `json:"ends_at"`
	NewStartsAt time.Time `json:"new_starts_at"`
	NewEndsAt   time.Time `json:"new_ends_at"`
}

// ScheduleConflictError refuses a save that would overlap other activities and lists the moves
// that would make room, or the activity that has none.
type ScheduleConflictError struct {
	Message   string             `json:"error"`
	Conflicts []ScheduleConflict `json:"schedule_conflicts"`
	NoRoom    *ScheduleConflict  `json:"no_room"`
}

func (e *ScheduleConflictError) Error() string { return e.Message }
func (e *ScheduleConflictError) Unwrap() error { return apperror.ErrConflict }

type Activity struct {
	ID              int64 `json:"id"`
	TripID          int64 `json:"trip_id"`
	CreatedByUserID int64 `json:"created_by_user_id"`
	Input
	Place     *places.Place `json:"place"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
}

type Conflict struct {
	ActivityIDs     [2]int64  `json:"activity_ids"`
	OverlapStartsAt time.Time `json:"overlap_starts_at"`
	OverlapEndsAt   time.Time `json:"overlap_ends_at"`
}

type TripWindow struct {
	StartDate, EndDate time.Time
	StartsAt, EndsAt   *time.Time
	TimeZone           string
}
