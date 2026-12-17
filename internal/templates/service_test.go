package templates

import (
	"errors"
	"strings"
	"testing"
	"time"

	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/places"
)

func ptr[T any](v T) *T { return &v }

func TestSnapshotAndLayOut(t *testing.T) {
	// Tokyo: 2026-03-10 23:30 local is 14:30 UTC, still day 1.
	src := Source{
		TripID: 7, TimeZone: "Asia/Tokyo", StartDate: "2026-03-10", EndDate: "2026-03-12", GroupSize: 4,
		Activities: []SourceActivity{
			{ID: 11, Title: "Late ramen", Category: "Food", StartsAt: time.Date(2026, 3, 10, 14, 30, 0, 0, time.UTC), EndsAt: time.Date(2026, 3, 10, 15, 30, 0, 0, time.UTC),
				Place: &places.Place{ID: 3}, Checklist: []string{"cash"}},
			{ID: 12, Title: "Temple", Category: "Activity", StartsAt: time.Date(2026, 3, 12, 0, 0, 0, 0, time.UTC), EndsAt: time.Date(2026, 3, 12, 2, 0, 0, 0, time.UTC)},
		},
		Prep: []SourcePrep{
			{ID: 21, Title: "Book ramen", Kind: "one_person", ActivityID: ptr(int64(11)), Date: ptr("2026-03-07")},
			{ID: 22, Title: "Pack", Kind: "everyone"},
		},
		Costs: []SourceCost{
			{Description: "Ramen", Currency: "JPY", Amount: "4000", Basis: "group", ActivityID: ptr(int64(11))},
			{Description: "Deposit", Currency: "JPY", Amount: "1000", Basis: "per_person", PrepTaskID: ptr(int64(21))},
			{Description: "Unlinked after delete", Currency: "JPY", Amount: "5", Basis: "group", ActivityID: ptr(int64(99))},
		},
	}
	content, days, err := snapshot(src)
	if err != nil {
		t.Fatal(err)
	}
	if days != 3 {
		t.Fatalf("days = %d", days)
	}
	a0, a1 := content.Activities[0], content.Activities[1]
	if a0.Day != 1 || a0.StartTime != "23:30" || a0.DurationMinutes != 60 || a0.Checklist[0] != "cash" || a0.Place.ID != 3 {
		t.Fatalf("activity 0 = %+v", a0)
	}
	if a1.Day != 3 || a1.StartTime != "09:00" || a1.Checklist == nil {
		t.Fatalf("activity 1 = %+v", a1)
	}
	if p := content.Prep[0]; *p.ActivityRef != 0 || *p.DayOffset != -3 {
		t.Fatalf("prep 0 = %+v", p)
	}
	if p := content.Prep[1]; p.ActivityRef != nil || p.DayOffset != nil {
		t.Fatalf("prep 1 = %+v", p)
	}
	if len(content.Costs) != 2 || *content.Costs[0].ActivityRef != 0 || *content.Costs[1].PrepRef != 0 {
		t.Fatalf("costs = %+v", content.Costs)
	}

	trip, err := layOut(Template{ID: 5, Name: "Tokyo", TimeZone: "Asia/Tokyo", DayCount: days, Content: &content}, "2027-01-01")
	if err != nil {
		t.Fatal(err)
	}
	if trip.StartDate != "2027-01-01" || trip.EndDate != "2027-01-03" || trip.TemplateID != 5 {
		t.Fatalf("trip = %+v", trip)
	}
	if got := trip.Activities[0].StartsAt; !got.Equal(time.Date(2027, 1, 1, 14, 30, 0, 0, time.UTC)) {
		t.Fatalf("activity 0 starts %v", got)
	}
	if got := trip.Activities[1].EndsAt; !got.Equal(time.Date(2027, 1, 3, 2, 0, 0, 0, time.UTC)) {
		t.Fatalf("activity 1 ends %v", got)
	}
	if *trip.Activities[0].PlaceID != 3 || *trip.Prep[0].Date != "2026-12-29" || *trip.Prep[0].ActivityRef != 0 {
		t.Fatalf("trip details = %+v %+v", trip.Activities[0], trip.Prep[0])
	}
}

func TestLayOutKeepsLocalTimeAcrossDST(t *testing.T) {
	// 09:00 in New York is 14:00 UTC in winter and 13:00 UTC in summer.
	tpl := Template{TimeZone: "America/New_York", DayCount: 1, Content: &Content{Activities: []Activity{{Day: 1, StartTime: "09:00", DurationMinutes: 30}}}}
	trip, err := layOut(tpl, "2027-07-01")
	if err != nil {
		t.Fatal(err)
	}
	if got := trip.Activities[0].StartsAt; !got.Equal(time.Date(2027, 7, 1, 13, 0, 0, 0, time.UTC)) {
		t.Fatalf("starts %v", got)
	}
}

func TestValidation(t *testing.T) {
	if _, err := layOut(Template{TimeZone: "UTC", DayCount: 1}, "01/02/2027"); !errors.Is(err, apperror.ErrInvalid) {
		t.Fatalf("bad date err = %v", err)
	}
	if _, err := validate(SaveInput{Name: "   "}); !errors.Is(err, apperror.ErrInvalid) {
		t.Fatalf("blank name err = %v", err)
	}
	long := make([]rune, 501)
	for i := range long {
		long[i] = 'é'
	}
	if _, err := validate(SaveInput{Name: "x", Description: string(long)}); !errors.Is(err, apperror.ErrInvalid) {
		t.Fatalf("long description err = %v", err)
	}
	// 70 Japanese characters are 210 bytes: too long for a trip name.
	if _, err := validate(SaveInput{Name: strings.Repeat("京", 70)}); !errors.Is(err, apperror.ErrInvalid) {
		t.Fatalf("long multibyte name err = %v", err)
	}
	if in, err := validate(SaveInput{Name: "  Tokyo  "}); err != nil || in.Name != "Tokyo" {
		t.Fatalf("trimmed = %q, %v", in.Name, err)
	}
}
