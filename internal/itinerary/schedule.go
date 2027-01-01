package itinerary

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"travel-planner/travel-planner-api/internal/apperror"
)

// notStay leaves out overnight stays, such as hotels: other activities happen during them.
// Keep it in step with isStay.
const notStay = `NOT (%[1]s.ends_at-%[1]s.starts_at >= interval '12 hours' AND
	(%[1]s.starts_at AT TIME ZONE %[1]s.time_zone)::date <> (%[1]s.ends_at AT TIME ZONE %[1]s.time_zone)::date)`

// scheduled is one activity's place in the trip's schedule.
type scheduled struct {
	ID       int64
	Title    string
	Version  int64
	StartsAt time.Time
	EndsAt   time.Time
}

func localDay(instant time.Time, zone *time.Location) time.Time {
	year, month, day := instant.In(zone).Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func isStay(start, end time.Time, zone *time.Location) bool {
	return end.Sub(start) >= 12*time.Hour && !localDay(start, zone).Equal(localDay(end, zone))
}

// fits reports whether the times are inside the trip's exact times, or else on its days.
func (w TripWindow) fits(start, end time.Time, zone *time.Location) bool {
	if w.StartsAt != nil {
		return !start.Before(*w.StartsAt) && !end.After(*w.EndsAt)
	}
	return !localDay(start, zone).Before(w.StartDate) && !localDay(end, zone).After(w.EndDate)
}

// pushLater moves everything that conflicts with the saved times to after them, in order.
// Each keeps its length, and a free gap absorbs the rest of the push. The others must be in
// start order. It stops at the first activity with no room left on its own day.
func pushLater(start, end time.Time, others []scheduled, window TripWindow, zone *time.Location) ([]ScheduleConflict, *ScheduleConflict) {
	moves := []ScheduleConflict{}
	if isStay(start, end, zone) {
		return moves, nil
	}
	next := end
	for _, a := range others {
		if !a.EndsAt.After(start) || isStay(a.StartsAt, a.EndsAt, zone) {
			continue
		}
		if !a.StartsAt.Before(next) {
			break
		}
		move := ScheduleConflict{ID: a.ID, Title: a.Title, Version: a.Version, StartsAt: a.StartsAt.UTC(), EndsAt: a.EndsAt.UTC(),
			NewStartsAt: next, NewEndsAt: next.Add(a.EndsAt.Sub(a.StartsAt))}
		day := localDay(a.StartsAt, zone)
		ranOvernight := !localDay(a.EndsAt, zone).Equal(day)
		if !localDay(move.NewStartsAt, zone).Equal(day) ||
			(!ranOvernight && !localDay(move.NewEndsAt, zone).Equal(day)) ||
			!window.fits(move.NewStartsAt, move.NewEndsAt, zone) {
			return moves, &move
		}
		moves = append(moves, move)
		next = move.NewEndsAt
	}
	return moves, nil
}

// applyMoves returns the schedule with the moves made, and whether they can be: every moved
// activity is unchanged since it was read, and neither it nor the saved times overlap another.
func applyMoves(start, end time.Time, others []scheduled, moves []ActivityMove, zone *time.Location) ([]scheduled, bool) {
	wanted := make(map[int64]ActivityMove, len(moves))
	for _, move := range moves {
		wanted[move.ID] = move
	}
	changed := []scheduled{{StartsAt: start, EndsAt: end}}
	result := make([]scheduled, len(others))
	for i, a := range others {
		if move, ok := wanted[a.ID]; ok {
			if move.Version != a.Version {
				return nil, false
			}
			a.StartsAt, a.EndsAt = move.StartsAt.UTC(), move.StartsAt.UTC().Add(a.EndsAt.Sub(a.StartsAt))
			changed = append(changed, a)
			delete(wanted, a.ID)
		}
		result[i] = a
	}
	if len(wanted) > 0 {
		return nil, false
	}
	for _, a := range changed {
		if isStay(a.StartsAt, a.EndsAt, zone) {
			continue
		}
		for _, b := range append(result, changed[0]) {
			if a.ID != b.ID && !isStay(b.StartsAt, b.EndsAt, zone) && a.StartsAt.Before(b.EndsAt) && b.StartsAt.Before(a.EndsAt) {
				return nil, false
			}
		}
	}
	return changed[1:], true
}

// reschedule makes the moves sent with an activity, or refuses the save and proposes the ones
// it needs. The caller holds the trip lock. id is 0 for a new activity.
func reschedule(ctx context.Context, tx pgx.Tx, tripID, id int64, in Input, window TripWindow) error {
	zone, err := time.LoadLocation(window.TimeZone)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, "SELECT id,title,version,starts_at,ends_at FROM itinerary_items WHERE trip_id=$1 AND id<>$2 ORDER BY starts_at,id", tripID, id)
	if err != nil {
		return err
	}
	others, err := pgx.CollectRows(rows, pgx.RowToStructByPos[scheduled])
	if err != nil {
		return err
	}
	moved, ok := applyMoves(in.StartsAt, in.EndsAt, others, in.MoveActivities, zone)
	if !ok {
		moves, blocked := pushLater(in.StartsAt, in.EndsAt, others, window, zone)
		return scheduleError(moves, blocked)
	}
	for _, a := range moved {
		if !window.fits(a.StartsAt, a.EndsAt, zone) {
			return fmt.Errorf("%w: activity times must fall within trip times", apperror.ErrInvalid)
		}
		if _, err := tx.Exec(ctx, "UPDATE itinerary_items SET starts_at=$3,ends_at=$4,version=version+1,updated_at=now() WHERE trip_id=$1 AND id=$2", tripID, a.ID, a.StartsAt, a.EndsAt); err != nil {
			return err
		}
	}
	return nil
}

func scheduleError(moves []ScheduleConflict, blocked *ScheduleConflict) error {
	message := "the schedule changed; save again"
	if blocked != nil {
		message = fmt.Sprintf("“%s” has no room later that day. Choose another time or move it first.", blocked.Title)
	} else if len(moves) > 0 {
		message = fmt.Sprintf("this time overlaps “%s”. Choose another time or move it.", moves[0].Title)
	}
	return &ScheduleConflictError{Message: fmt.Sprintf("%s: %s", apperror.ErrConflict, message), Conflicts: moves, NoRoom: blocked}
}
