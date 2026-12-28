package templates

import (
	"time"

	"travel-planner/travel-planner-api/internal/memberships"
	"travel-planner/travel-planner-api/internal/places"
)

// Template is a frozen, people-free copy of a trip's plan. Times are relative:
// day 1 is the trip's first day, in the template's time zone.
type Template struct {
	ID                 int64  `json:"id"`
	AuthorUserID       int64  `json:"author_user_id"`
	SourceTripID       *int64 `json:"source_trip_id"`
	Name               string `json:"name"`
	Description        string `json:"description"`
	Destination        string `json:"destination"`
	DestinationPlaceID *int64 `json:"destination_place_id"`
	TimeZone           string `json:"time_zone"`
	DayCount           int    `json:"day_count"`
	GroupSize          int    `json:"group_size"`
	Visibility         string `json:"visibility"`
	// Cover is one of Covers, or null for the app to suggest one.
	Cover  *string `json:"cover"`
	Author Author  `json:"author"`
	IsMine bool    `json:"is_mine"`
	// CostEach is one person's share of all costs, one entry per currency.
	CostEach  []Money   `json:"cost_each"`
	Content   *Content  `json:"content,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Author is what other people see of whoever saved a template.
type Author struct {
	DisplayName string  `json:"display_name"`
	AvatarURL   *string `json:"avatar_url"`
}

type Money struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount_minor"`
}

// ListFilter: Scope is "mine" (default) or "discover"; Days is "", "short" (1–3), "medium" (4–6) or "long" (7+).
type ListFilter struct {
	Scope, Q, Days string
	Limit, Offset  int
}

// Content refers between its parts by Ref, a position in Activities or Prep.
type Content struct {
	Activities []Activity `json:"activities"`
	Prep       []Prep     `json:"prep"`
	Costs      []Cost     `json:"costs"`
}

// The ID fields name the trip's item in a preview; saved templates leave them out.
type Activity struct {
	ID              int64         `json:"id,omitempty"`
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
	ID          int64  `json:"id,omitempty"`
	Ref         int    `json:"ref"`
	Title       string `json:"title"`
	Kind        string `json:"kind"`
	ActivityRef *int   `json:"activity_ref"`
	// DayOffset is days from the trip's first day; negative means before it.
	DayOffset *int `json:"day_offset"`
	// DueOffset is the deadline, counted the same way.
	DueOffset *int `json:"due_offset"`
}

type Cost struct {
	ID          int64  `json:"id,omitempty"`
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
	// Cover is one of Covers, or empty for none; PATCH replaces it like the other fields.
	Cover string `json:"cover"`
	// Visibility is private or public. Saving defaults to private and only the
	// trip's owner may save public. PATCH keeps it when empty and can only stop
	// sharing: a private template is shared by saving it again from the trip.
	Visibility string `json:"visibility"`
	// Keep limits a save to the trip items the owner reviewed; PATCH refuses it.
	Keep *Keep `json:"keep"`
	// Fingerprint is the reviewed preview's; required with Keep. A trip that
	// changed since makes the save fail, so nothing unseen is published.
	Fingerprint string `json:"fingerprint,omitempty"`
}

// Keep names the trip items a template keeps; anything else, including items
// added after the review, is left out. An activity left out takes its checklist
// and costs with it; a prep task, its costs.
type Keep struct {
	ActivityIDs []int64 `json:"activity_ids"`
	PrepIDs     []int64 `json:"prep_ids"`
	ExpenseIDs  []int64 `json:"expense_ids"`
	// Checklist maps a kept activity's ID to the checklist texts it keeps.
	Checklist map[int64][]string `json:"checklist"`
}

// Preview is what saving the trip would keep, with each item's trip ID.
type Preview struct {
	TimeZone  string  `json:"time_zone"`
	DayCount  int     `json:"day_count"`
	GroupSize int     `json:"group_size"`
	Content   Content `json:"content"`
	// Fingerprint identifies this exact preview; saving with Keep sends it back.
	Fingerprint string `json:"fingerprint"`
}

// Covers are the drawings a template can use, as in migration 00029.
var Covers = []string{"temple", "coast", "market", "terraces", "peaks", "river", "pines", "city", "desert", "snow", "countryside", "hills"}

type UseInput struct {
	StartDate string `json:"start_date"`
	// Name is optional; the template's name is used when it is empty.
	Name string `json:"name"`
	// BringCosts copies the template's costs into the trip as estimates.
	BringCosts bool `json:"bring_costs"`
}

// Source is what a trip holds when it is saved as a template.
type Source struct {
	TripID             int64
	Role               memberships.Role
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
	DueDate     *string
}

type SourceCost struct {
	ID                                   int64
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
	Costs              []NewCost
}

type NewActivity struct {
	Title, Category  string
	StartsAt, EndsAt time.Time
	PlaceID          *int64
	Checklist        []string
}

// NewCost is a template cost on real dates; Amount is per person for the per_person basis.
type NewCost struct {
	Description, Currency, Amount, Basis, Date string
	ActivityRef, PrepRef                       *int
}

type NewPrep struct {
	Title, Kind string
	ActivityRef *int
	Date        *string
	DueDate     *string
}
