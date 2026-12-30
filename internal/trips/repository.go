package trips

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/expenses"
	"travel-planner/travel-planner-api/internal/memberships"
)

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

const columns = "id, name, destination, to_char(start_date, 'YYYY-MM-DD'), to_char(end_date, 'YYYY-MM-DD'), time_zone, destination_place_id, starts_at, ends_at, source_template_id, currency, created_at, updated_at"

func scan(row pgx.Row) (Trip, error) {
	var t Trip
	err := row.Scan(&t.ID, &t.Name, &t.Destination, &t.StartDate, &t.EndDate, &t.TimeZone, &t.DestinationPlaceID, &t.StartsAt, &t.EndsAt, &t.SourceTemplateID, &t.Currency, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, apperror.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == "trips_destination_place_id_fkey" {
		return t, apperror.ErrInvalid
	}
	if err != nil {
		return t, err
	}
	t.CreatedAt = t.CreatedAt.UTC()
	t.UpdatedAt = t.UpdatedAt.UTC()
	if t.StartsAt != nil {
		v := t.StartsAt.UTC()
		t.StartsAt = &v
	}
	if t.EndsAt != nil {
		v := t.EndsAt.UTC()
		t.EndsAt = &v
	}
	return t, err
}

func (r *Repository) Destination(ctx context.Context, id int64) (Destination, error) {
	var d Destination
	err := r.pool.QueryRow(ctx, "SELECT name,kind,time_zone FROM places WHERE id=$1", id).Scan(&d.Name, &d.Kind, &d.TimeZone)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, apperror.ErrInvalid
	}
	return d, err
}

func (r *Repository) Create(ctx context.Context, ownerUserID int64, in Input) (Trip, error) {
	return scan(r.pool.QueryRow(ctx, "INSERT INTO trips (owner_user_id, name, destination, start_date, end_date, time_zone, destination_place_id, starts_at, ends_at, currency) VALUES ($1,$2,$3,$4::text::date,$5::text::date,$6,$7,$8,$9,$10) RETURNING "+columns, ownerUserID, in.Name, in.Destination, in.StartDate, in.EndDate, in.TimeZone, in.DestinationPlaceID, in.StartsAt, in.EndsAt, expenses.DefaultCurrency(in.TimeZone)))
}
func (r *Repository) Get(ctx context.Context, id int64) (Trip, error) {
	return scan(r.pool.QueryRow(ctx, "SELECT "+columns+" FROM trips WHERE id=$1", id))
}
func (r *Repository) List(ctx context.Context, ownerUserID int64, limit, offset int) ([]Trip, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+columns+` FROM trips t
		WHERE t.owner_user_id=$1 OR EXISTS(SELECT 1 FROM trip_members tm WHERE tm.trip_id=t.id AND tm.user_id=$1)
		ORDER BY t.id DESC LIMIT $2 OFFSET $3`, ownerUserID, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Trip, error) { return scan(row) })
}
func (r *Repository) Update(ctx context.Context, actor, id int64, in Input) (Trip, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Trip{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := memberships.LockRole(ctx, tx, actor, id, memberships.RoleOwner, memberships.RoleEditor); err != nil {
		return Trip{}, err
	}
	outside, busy, err := splitByWindow(ctx, tx, id, in)
	if err != nil {
		return Trip{}, err
	}
	if len(outside) > 0 {
		moves := make(map[int64]ActivityMove, len(in.MoveActivities))
		for _, move := range in.MoveActivities {
			moves[move.ID] = move
		}
		for _, a := range outside {
			if slices.Contains(in.DeleteActivityIDs, a.ID) {
				_, err = tx.Exec(ctx, "DELETE FROM itinerary_items WHERE trip_id=$1 AND id=$2", id, a.ID)
			} else if move, ok := moves[a.ID]; ok {
				end := move.StartsAt.Add(a.EndsAt.Sub(a.StartsAt))
				if move.EndsAt != nil {
					end = *move.EndsAt
				}
				_, err = tx.Exec(ctx, "UPDATE itinerary_items SET starts_at=$3, ends_at=$4, version=version+1, updated_at=now() WHERE trip_id=$1 AND id=$2", id, a.ID, move.StartsAt, end)
			} else {
				return Trip{}, outsideError(outside, busy, in.TimeZone)
			}
			if err != nil {
				return Trip{}, err
			}
		}
		// A move must land inside the new window too; returning rolls everything back.
		remaining, _, err := splitByWindow(ctx, tx, id, in)
		if err != nil {
			return Trip{}, err
		}
		if len(remaining) > 0 {
			return Trip{}, outsideError(outside, busy, in.TimeZone)
		}
	}
	t, err := scan(tx.QueryRow(ctx, "UPDATE trips SET name=$2, destination=$3, start_date=$4::text::date, end_date=$5::text::date, time_zone=$6, destination_place_id=$7, starts_at=$8, ends_at=$9, currency=$10, updated_at=now() WHERE id=$1 RETURNING "+columns, id, in.Name, in.Destination, in.StartDate, in.EndDate, in.TimeZone, in.DestinationPlaceID, in.StartsAt, in.EndsAt, expenses.DefaultCurrency(in.TimeZone)))
	if err != nil {
		return Trip{}, err
	}
	if _, err := tx.Exec(ctx, "UPDATE itinerary_items SET time_zone=$2, updated_at=now() WHERE trip_id=$1 AND time_zone<>$2", id, in.TimeZone); err != nil {
		return Trip{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Trip{}, err
	}
	return t, nil
}

// splitByWindow separates the activities that do not fit the trip's new window from when the rest run.
func splitByWindow(ctx context.Context, tx pgx.Tx, id int64, in Input) ([]OutsideActivity, []Interval, error) {
	rows, err := tx.Query(ctx, `SELECT id, title, starts_at, ends_at,
		($2::timestamptz IS NOT NULL AND (starts_at<$2 OR ends_at>$3::timestamptz)) OR
		($2::timestamptz IS NULL AND ((starts_at AT TIME ZONE $6)::date<$4::text::date OR (ends_at AT TIME ZONE $6)::date>$5::text::date))
		FROM itinerary_items WHERE trip_id=$1 ORDER BY starts_at, id`,
		id, in.StartsAt, in.EndsAt, in.StartDate, in.EndDate, in.TimeZone)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	outside, busy := []OutsideActivity{}, []Interval{}
	for rows.Next() {
		var a OutsideActivity
		var isOutside bool
		if err := rows.Scan(&a.ID, &a.Title, &a.StartsAt, &a.EndsAt, &isOutside); err != nil {
			return nil, nil, err
		}
		a.StartsAt, a.EndsAt = a.StartsAt.UTC(), a.EndsAt.UTC()
		if isOutside {
			outside = append(outside, a)
		} else {
			busy = append(busy, a.Interval)
		}
	}
	return outside, busy, rows.Err()
}

// outsideError names the earliest activity so people know what to move.
func outsideError(outside []OutsideActivity, busy []Interval, timeZone string) error {
	zone, err := time.LoadLocation(timeZone)
	if err != nil {
		return err
	}
	subject, them := fmt.Sprintf("“%s” on %s", outside[0].Title, outside[0].StartsAt.In(zone).Format("Jan 2")), "it"
	if len(outside) > 1 {
		subject, them = fmt.Sprintf("%s and %d more", subject, len(outside)-1), "them"
	}
	return &ActivitiesOutsideError{
		Message:    fmt.Sprintf("%s: %s would fall outside the new trip dates. Move or delete %s first.", apperror.ErrConflict, subject, them),
		TimeZone:   timeZone,
		Activities: outside,
		Busy:       busy,
	}
}

func (r *Repository) Delete(ctx context.Context, ownerUserID, id int64) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var owner int64
	if err := tx.QueryRow(ctx, "SELECT owner_user_id FROM trips WHERE id=$1 FOR UPDATE", id).Scan(&owner); errors.Is(err, pgx.ErrNoRows) {
		return apperror.ErrNotFound
	} else if err != nil {
		return err
	}
	if owner != ownerUserID {
		return apperror.ErrForbidden
	}
	if _, err := tx.Exec(ctx, "DELETE FROM trips WHERE id=$1", id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
