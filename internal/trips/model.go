package trips

import (
	"time"

	"travel-planner/travel-planner-api/internal/apperror"
)

type Input struct {
	Name               string     `json:"name"`
	Destination        string     `json:"destination"`
	StartDate          string     `json:"start_date"`
	EndDate            string     `json:"end_date"`
	TimeZone           string     `json:"time_zone"`
	DestinationPlaceID *int64     `json:"destination_place_id"`
	StartsAt           *time.Time `json:"starts_at"`
	EndsAt             *time.Time `json:"ends_at"`
	// Update only: what to do with activities that no longer fit the trip.
	MoveActivities    []ActivityMove `json:"move_activities,omitempty"`
	DeleteActivityIDs []int64        `json:"delete_activity_ids,omitempty"`
}

// ActivityMove gives an activity a new start; it keeps its length unless EndsAt is set.
type ActivityMove struct {
	ID       int64      `json:"id"`
	StartsAt time.Time  `json:"starts_at"`
	EndsAt   *time.Time `json:"ends_at,omitempty"`
}

type Interval struct {
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
}

type OutsideActivity struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Interval
}

// ActivitiesOutsideError lists every activity a trip edit would leave outside its new window,
// and when the remaining activities run, so a client can suggest free times.
type ActivitiesOutsideError struct {
	Message    string            `json:"error"`
	TimeZone   string            `json:"time_zone"`
	Activities []OutsideActivity `json:"activities"`
	Busy       []Interval        `json:"busy"`
}

func (e *ActivitiesOutsideError) Error() string { return e.Message }
func (e *ActivitiesOutsideError) Unwrap() error { return apperror.ErrConflict }

type Destination struct{ Name, Kind, TimeZone string }

type Trip struct {
	ID int64 `json:"id"`
	Input
	// SourceTemplateID names the template the trip was started from, if any.
	SourceTemplateID *int64 `json:"source_template_id"`
	// Currency is the one new costs start in, from the destination.
	Currency  string    `json:"currency"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
