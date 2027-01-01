package itinerary

import (
	"testing"
	"time"
)

func TestPushLater(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	// Nov 1 2026 has 25 hours: the clocks go back at 2 AM.
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 11, day, hour, minute, 0, 0, zone) }
	date := func(day int) time.Time { return time.Date(2026, 11, day, 0, 0, 0, 0, time.UTC) }
	window := TripWindow{StartDate: date(1), EndDate: date(4), TimeZone: zone.String()}
	leaves := at(3, 18, 0)
	arrives := at(1, 0, 0)
	exact := window
	exact.StartsAt, exact.EndsAt = &arrives, &leaves
	item := func(id int64, start, end time.Time) scheduled {
		return scheduled{ID: id, Title: "Item", Version: 1, StartsAt: start, EndsAt: end}
	}
	for _, tc := range []struct {
		name       string
		start, end time.Time
		others     []scheduled
		window     TripWindow
		want       []time.Time
		noRoom     int64
	}{
		{"chain stops at a gap", at(2, 12, 0), at(2, 14, 0), []scheduled{item(1, at(2, 13, 0), at(2, 15, 0)), item(2, at(2, 15, 30), at(2, 16, 0)), item(3, at(2, 17, 0), at(2, 18, 0))}, window, []time.Time{at(2, 14, 0), at(2, 16, 0)}, 0},
		{"gap absorbs the push", at(2, 12, 0), at(2, 13, 30), []scheduled{item(1, at(2, 13, 0), at(2, 14, 0)), item(2, at(2, 15, 0), at(2, 16, 0))}, window, []time.Time{at(2, 13, 30)}, 0},
		{"earlier one moves after", at(2, 14, 0), at(2, 15, 0), []scheduled{item(1, at(2, 13, 0), at(2, 15, 0))}, window, []time.Time{at(2, 15, 0)}, 0},
		{"touching ends", at(2, 12, 0), at(2, 13, 0), []scheduled{item(1, at(2, 11, 0), at(2, 12, 0)), item(2, at(2, 13, 0), at(2, 14, 0))}, window, nil, 0},
		{"hotel never moves", at(2, 19, 0), at(2, 20, 0), []scheduled{item(1, at(2, 15, 0), at(3, 11, 0)), item(2, at(2, 19, 30), at(2, 20, 0))}, window, []time.Time{at(2, 20, 0)}, 0},
		{"saving a hotel", at(2, 15, 0), at(3, 11, 0), []scheduled{item(1, at(2, 19, 0), at(2, 20, 0))}, window, nil, 0},
		{"past midnight", at(2, 20, 0), at(2, 23, 30), []scheduled{item(1, at(2, 21, 0), at(2, 22, 0))}, window, nil, 1},
		{"already overnight", at(2, 21, 0), at(2, 23, 30), []scheduled{item(1, at(2, 22, 0), at(3, 1, 0))}, window, []time.Time{at(2, 23, 30)}, 0},
		{"overnight would start next day", at(2, 21, 0), at(3, 0, 30), []scheduled{item(1, at(2, 22, 0), at(3, 1, 0))}, window, nil, 1},
		{"trip ends first", at(3, 15, 0), at(3, 17, 0), []scheduled{item(1, at(3, 16, 0), at(3, 17, 30))}, exact, nil, 1},
		{"long clock-change day", at(1, 0, 30), at(1, 23, 0), []scheduled{item(1, at(1, 22, 0), at(1, 22, 45))}, window, []time.Time{at(1, 23, 0)}, 0},
	} {
		moves, blocked := pushLater(tc.start, tc.end, tc.others, tc.window, zone)
		if (blocked == nil) != (tc.noRoom == 0) || (blocked != nil && blocked.ID != tc.noRoom) || len(moves) != len(tc.want) {
			t.Fatalf("%s: moves = %+v, no room = %+v", tc.name, moves, blocked)
		}
		confirmed := []ActivityMove{}
		for i, move := range moves {
			if !move.NewStartsAt.Equal(tc.want[i]) || move.NewEndsAt.Sub(move.NewStartsAt) != move.EndsAt.Sub(move.StartsAt) {
				t.Fatalf("%s: move %d = %+v", tc.name, i, move)
			}
			confirmed = append(confirmed, ActivityMove{ID: move.ID, Version: move.Version, StartsAt: move.NewStartsAt})
		}
		if blocked != nil {
			continue
		}
		if moved, ok := applyMoves(tc.start, tc.end, tc.others, confirmed, zone); !ok || len(moved) != len(confirmed) {
			t.Fatalf("%s: the proposed moves were refused", tc.name)
		}
		if len(confirmed) > 0 {
			if _, ok := applyMoves(tc.start, tc.end, tc.others, nil, zone); ok {
				t.Fatalf("%s: a conflict saved without its moves", tc.name)
			}
			confirmed[0].Version++
			if _, ok := applyMoves(tc.start, tc.end, tc.others, confirmed, zone); ok {
				t.Fatalf("%s: a stale move was accepted", tc.name)
			}
		}
	}
}
