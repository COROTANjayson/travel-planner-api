package templates

import (
	"time"

	"travel-planner/travel-planner-api/internal/places"
)

// Template is a frozen, people-free copy of a trip's plan. Times are relative:
// day 1 is the trip's first day, in the template's time zone.
type Template struct {
	ID                 int64     `json:"id"`
	AuthorUserID       int64     `json:"author_user_id"`
	SourceTripID       *int64    `json:"source_trip_id"`
	Name               string    `json:"name"`
	Description        string    `json:"description"`
	Destination        string    `json:"destination"`
	DestinationPlaceID *int64    `json:"destination_place_id"`
	TimeZone           string    `json:"time_zone"`
	DayCount           int       `json:"day_count"`
	GroupSize          int       `json:"group_size"`
	Visibility         string    `json:"visibility"`
	Content            *Content  `json:"content,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// Content refers between its parts by Ref, a position in Activities or Prep.
type Content struct {
	Activities []Activity `json:"activities"`
	Prep       []Prep     `json:"prep"`
	Costs      []Cost     `json:"costs"`
}

type Activity struct {
	Ref             int           `json:"ref"`
	Title           string        `json:"title"`
	Category        string        `json:"category"`
	Day             int           `json:"day"`
	StartTime       string        `json:"start_time"` // HH:MM local
	DurationMinutes int           `json:"duration_minutes"`
	Place           *places.Place `json:"place"`
	Checklist       []string      `json:"checklist"`
}

type Prep struct {
	Ref         int    `json:"ref"`
	Title       string `json:"title"`
	Kind        string `json:"kind"`
	ActivityRef *int   `json:"activity_ref"`
	// DayOffset is days from the trip's first day; negative means before it.
	DayOffset *int `json:"day_offset"`
}

type Cost struct {
	Description string `json:"description"`
	Currency    string `json:"currency"`
	Amount      string `json:"amount_minor"`
	Basis       string `json:"amount_basis"` // group or per_person
	ActivityRef *int   `json:"activity_ref"`
	PrepRef     *int   `json:"prep_ref"`
}

type SaveInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type UseInput struct {
	StartDate string `json:"start_date"`
}

// Source is what a trip holds when it is saved as a template.
type Source struct {
	TripID             int64
	Name               string
	Destination        string
	DestinationPlaceID *int64
	TimeZone           string
	StartDate          string
	EndDate            string
	GroupSize          int
	Activities         []SourceActivity
	Prep               []SourcePrep
	Costs              []SourceCost
}

type SourceActivity struct {
	ID               int64
	Title, Category  string
	StartsAt, EndsAt time.Time
	Place            *places.Place
	Checklist        []string
}

type SourcePrep struct {
	ID          int64
	Title, Kind string
	ActivityID  *int64
	Date        *string
}

type SourceCost struct {
	Description, Currency, Amount, Basis string
	ActivityID, PrepTaskID               *int64
}

// NewTrip is a template laid onto real dates, ready to insert.
type NewTrip struct {
	TemplateID         int64
	Name               string
	Destination        string
	DestinationPlaceID *int64
	TimeZone           string
	StartDate, EndDate string
	Activities         []NewActivity
	Prep               []NewPrep
}

type NewActivity struct {
	Title, Category  string
	StartsAt, EndsAt time.Time
	PlaceID          *int64
	Checklist        []string
}

type NewPrep struct {
	Title, Kind string
	ActivityRef *int
	Date        *string
}
