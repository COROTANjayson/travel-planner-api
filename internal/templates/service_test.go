package templates

import (
	"errors"
	"slices"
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
			{ID: 21, Title: "Book ramen", Kind: "one_person", ActivityID: ptr(int64(11)), Date: ptr("2026-03-07"), DueDate: ptr("2026-03-01")},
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
	if p := content.Prep[0]; *p.ActivityRef != 0 || *p.DayOffset != -3 || *p.DueOffset != -9 {
		t.Fatalf("prep 0 = %+v", p)
	}
	if p := content.Prep[1]; p.ActivityRef != nil || p.DayOffset != nil || p.DueOffset != nil {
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
	if *trip.Activities[0].PlaceID != 3 || *trip.Prep[0].Date != "2026-12-29" || *trip.Prep[0].DueDate != "2026-12-23" || trip.Prep[1].DueDate != nil || *trip.Prep[0].ActivityRef != 0 {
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
	if _, err := validate(SaveInput{Name: "Trip", Cover: "volcano"}); !errors.Is(err, apperror.ErrInvalid) {
		t.Fatalf("unknown cover err = %v", err)
	}
	for _, cover := range append([]string{""}, Covers...) {
		if _, err := validate(SaveInput{Name: "Trip", Cover: cover}); err != nil {
			t.Fatalf("cover %q err = %v", cover, err)
		}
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

func TestCostEach(t *testing.T) {
	got, err := costEach([]Cost{
		{Currency: "JPY", Amount: "54000", Basis: "group"},
		{Currency: "PHP", Amount: "50000", Basis: "per_person"},
		{Currency: "JPY", Amount: "4500", Basis: "per_person"},
		{Currency: "JPY", Amount: "10", Basis: "group"}, // 10/3 rounds down to 3
	}, 3)
	if err != nil {
		t.Fatal(err)
	}
	want := []Money{{"JPY", "22503"}, {"PHP", "50000"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("costEach = %+v, want %+v", got, want)
	}
	// Group costs are summed before dividing: the trip's even split gives one person
	// ₱18,066.67 of ₱54,200, so per-cost flooring (₱18,066.66) disagreed with it.
	if got, _ := costEach([]Cost{
		{Currency: "PHP", Amount: "1680000", Basis: "group"},
		{Currency: "PHP", Amount: "2240000", Basis: "group"},
		{Currency: "PHP", Amount: "1095000", Basis: "group"},
		{Currency: "PHP", Amount: "135000", Basis: "per_person"},
	}, 3); got[0].Amount != "1806667" {
		t.Fatalf("summed group share = %+v, want 1806667", got)
	}
	if got, _ := costEach([]Cost{{Currency: "EUR", Amount: "1", Basis: "group"}}, 2); got[0].Amount != "0" {
		t.Fatalf("half a cent = %+v, want rounded down to 0", got)
	}
	if got, _ := costEach(nil, 3); len(got) != 0 {
		t.Fatalf("no costs = %+v", got)
	}
	if got, _ := costEach([]Cost{{Currency: "EUR", Amount: "900", Basis: "group"}}, 1); got[0].Amount != "900" {
		t.Fatalf("solo group cost = %+v", got)
	}
	if _, err := costEach([]Cost{{Currency: "EUR", Amount: "9223372036854775807", Basis: "per_person"}, {Currency: "EUR", Amount: "1", Basis: "per_person"}}, 1); !errors.Is(err, apperror.ErrInvalid) {
		t.Fatalf("overflow err = %v", err)
	}
}

func TestKeepOnlyCascades(t *testing.T) {
	id := func(n int64) *int64 { return &n }
	at := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	src := Source{
		TimeZone: "UTC", StartDate: "2027-01-01", EndDate: "2027-01-02",
		Activities: []SourceActivity{
			{ID: 1, Title: "Museum", StartsAt: at, EndsAt: at.Add(time.Hour), Checklist: []string{"Tickets", "Return Ana's umbrella"}},
			{ID: 2, Title: "Dinner", StartsAt: at.Add(10 * time.Hour), EndsAt: at.Add(11 * time.Hour)},
		},
		Prep: []SourcePrep{{ID: 10, Title: "Book dinner", ActivityID: id(2)}, {ID: 11, Title: "Visa"}, {ID: 12, Title: "Pack"}},
		Costs: []SourceCost{
			{ID: 20, Description: "Entry", ActivityID: id(1), Amount: "100"},
			{ID: 21, Description: "Set menu", ActivityID: id(2), Amount: "200"},
			{ID: 22, Description: "Visa fee", PrepTaskID: id(11), Amount: "300"},
			{ID: 23, Description: "Guide", ActivityID: id(1), Amount: "400"},
		},
	}
	// Dinner (2), Visa (11) and Guide (23) are unticked; activity 3 and prep 13
	// were added after the review, so they are not named and stay out too.
	src.Activities = append(src.Activities, SourceActivity{ID: 3, Title: "Added later", StartsAt: at, EndsAt: at.Add(time.Hour)})
	src.Prep = append(src.Prep, SourcePrep{ID: 13, Title: "Added later"})
	content, _, err := snapshot(keepOnly(src, &Keep{
		ActivityIDs: []int64{1}, PrepIDs: []int64{10, 12}, ExpenseIDs: []int64{20, 21, 22},
		Checklist: map[int64][]string{1: {"Tickets"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	// Dinner goes with its cost; its prep task stays, unlinked; Visa goes with its fee.
	if len(content.Activities) != 1 || content.Activities[0].Title != "Museum" || !slices.Equal(content.Activities[0].Checklist, []string{"Tickets"}) {
		t.Fatalf("activities = %+v", content.Activities)
	}
	if len(content.Prep) != 2 || content.Prep[0].Title != "Book dinner" || content.Prep[0].ActivityRef != nil || content.Prep[1].Title != "Pack" {
		t.Fatalf("prep = %+v", content.Prep)
	}
	if len(content.Costs) != 1 || content.Costs[0].Description != "Entry" || *content.Costs[0].ActivityRef != 0 || content.Costs[0].ID != 20 {
		t.Fatalf("costs = %+v", content.Costs)
	}
	// The source is untouched, and everything stays without a keep list.
	if all, _, _ := snapshot(keepOnly(src, nil)); len(all.Activities) != 3 || len(all.Costs) != 4 || len(src.Activities[0].Checklist) != 2 {
		t.Fatalf("no keep = %+v, source checklist %v", all, src.Activities[0].Checklist)
	}
	// Any change to what the review showed changes the fingerprint.
	before, err := preview(src)
	if err != nil || len(before.Fingerprint) != 64 {
		t.Fatalf("preview = %+v, %v", before, err)
	}
	src.Activities[0].Title = "Ana's flat"
	if after, _ := preview(src); after.Fingerprint == before.Fingerprint {
		t.Fatal("an edited title kept the fingerprint")
	}
	// Someone else picking the same place only bumps its timestamps: not a change.
	src.Activities[0].Place = &places.Place{ID: 7, Candidate: places.Candidate{Name: "Louvre"}, UpdatedAt: at}
	placed, _ := preview(src)
	src.Activities[0].Place = &places.Place{ID: 7, Candidate: places.Candidate{Name: "Louvre"}, UpdatedAt: at.Add(time.Hour), RefreshedAt: at.Add(time.Hour)}
	if bumped, _ := preview(src); bumped.Fingerprint != placed.Fingerprint || !bumped.Content.Activities[0].Place.UpdatedAt.Equal(at.Add(time.Hour)) {
		t.Fatal("place timestamps changed the fingerprint, or the preview lost them")
	}
	src.Activities[0].Place = &places.Place{ID: 7, Candidate: places.Candidate{Name: "Louvre Museum"}, UpdatedAt: at}
	if renamed, _ := preview(src); renamed.Fingerprint == placed.Fingerprint {
		t.Fatal("a renamed place kept the fingerprint")
	}
	content.clearIDs()
	if content.Activities[0].ID != 0 || content.Prep[0].ID != 0 || content.Costs[0].ID != 0 {
		t.Fatalf("ids not cleared: %+v", content)
	}
}
