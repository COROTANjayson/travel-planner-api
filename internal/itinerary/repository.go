package itinerary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/memberships"
)

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

const columns = `i.id, i.trip_id, i.created_by_user_id, i.title, i.starts_at, i.ends_at, i.time_zone, i.notes,
	i.place_id, i.created_at, i.updated_at, i.category, i.checklist, i.version, CASE WHEN p.id IS NULL THEN NULL ELSE jsonb_build_object(
	'id',p.id,'provider',p.provider,'provider_place_id',p.provider_place_id,'name',p.name,'address',p.address,
	'latitude',p.latitude,'longitude',p.longitude,'time_zone',p.time_zone,'kind',p.kind,'refreshed_at',p.refreshed_at,
	'created_at',p.created_at,'updated_at',p.updated_at) END`

func scan(row pgx.Row) (Activity, error) {
	var a Activity
	var placeJSON []byte
	var category string
	var checklistJSON []byte
	err := row.Scan(&a.ID, &a.TripID, &a.CreatedByUserID, &a.Title, &a.StartsAt, &a.EndsAt, &a.TimeZone, &a.Notes, &a.PlaceID, &a.CreatedAt, &a.UpdatedAt, &category, &checklistJSON, &a.Version, &placeJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, apperror.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		if pgErr.ConstraintName == "itinerary_items_place_id_fkey" {
			return a, apperror.ErrInvalid
		}
		return a, apperror.ErrNotFound
	}
	if err != nil {
		return a, err
	}
	var checklist []ChecklistItem
	if err := json.Unmarshal(checklistJSON, &checklist); err != nil {
		return a, err
	}
	a.Category, a.Checklist = &category, &checklist
	if placeJSON != nil {
		if err := json.Unmarshal(placeJSON, &a.Place); err != nil {
			return a, err
		}
	}
	a.StartsAt, a.EndsAt = a.StartsAt.UTC(), a.EndsAt.UTC()
	a.CreatedAt, a.UpdatedAt = a.CreatedAt.UTC(), a.UpdatedAt.UTC()
	return a, err
}
func (r *Repository) Create(ctx context.Context, userID, tripID int64, in Input) (Activity, error) {
	checklistJSON, err := json.Marshal(in.Checklist)
	if err != nil {
		return Activity{}, err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Activity{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := memberships.LockRole(ctx, tx, userID, tripID, memberships.RoleOwner, memberships.RoleEditor); err != nil {
		return Activity{}, err
	}
	window, err := checkWindowLocked(ctx, tx, tripID, in)
	if err != nil {
		return Activity{}, err
	}
	if previous, err := previousPlan(ctx, tx, userID, tripID, 0, in); err != nil {
		return Activity{}, err
	} else if previous != nil {
		return *previous, nil
	}
	if err := reschedule(ctx, tx, tripID, 0, in, window); err != nil {
		return Activity{}, err
	}
	a, err := scan(tx.QueryRow(ctx, `WITH saved AS (INSERT INTO itinerary_items (created_by_user_id,trip_id,title,starts_at,ends_at,time_zone,notes,place_id,category,checklist)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb) RETURNING *) SELECT `+columns+` FROM saved i LEFT JOIN places p ON p.id=i.place_id`,
		userID, tripID, in.Title, in.StartsAt, in.EndsAt, in.TimeZone, in.Notes, in.PlaceID, in.Category, checklistJSON))
	if err != nil {
		return Activity{}, err
	}
	if err := finishPlan(ctx, tx, userID, tripID, 0, in, a); err != nil {
		return Activity{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Activity{}, err
	}
	return a, nil
}

func (r *Repository) TripWindow(ctx context.Context, tripID int64) (TripWindow, error) {
	var w TripWindow
	err := r.pool.QueryRow(ctx, "SELECT start_date,end_date,starts_at,ends_at,time_zone FROM trips WHERE id=$1", tripID).Scan(&w.StartDate, &w.EndDate, &w.StartsAt, &w.EndsAt, &w.TimeZone)
	if errors.Is(err, pgx.ErrNoRows) {
		err = apperror.ErrNotFound
	}
	return w, err
}

func checkWindowLocked(ctx context.Context, tx pgx.Tx, tripID int64, in Input) (TripWindow, error) {
	var w TripWindow
	err := tx.QueryRow(ctx, "SELECT start_date,end_date,starts_at,ends_at,time_zone FROM trips WHERE id=$1 FOR UPDATE", tripID).Scan(&w.StartDate, &w.EndDate, &w.StartsAt, &w.EndsAt, &w.TimeZone)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, apperror.ErrNotFound
	}
	if err != nil {
		return w, err
	}
	zone, err := time.LoadLocation(w.TimeZone)
	if err != nil {
		return w, err
	}
	if in.TimeZone != w.TimeZone || !w.fits(in.StartsAt, in.EndsAt, zone) {
		return w, apperror.ErrInvalid
	}
	return w, nil
}

func (r *Repository) Overlaps(ctx context.Context, tripID int64, start, end time.Time, excludeID int64) ([]Activity, error) {
	rows, err := r.pool.Query(ctx, "SELECT "+columns+" FROM itinerary_items i LEFT JOIN places p ON p.id=i.place_id WHERE i.trip_id=$1 AND i.id<>$4 AND i.starts_at<$3 AND i.ends_at>$2 AND "+fmt.Sprintf(notStay, "i")+" ORDER BY i.starts_at,i.id LIMIT 11", tripID, start, end, excludeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]Activity, 0)
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, a)
	}
	if len(items) > 10 {
		items = items[:10]
	}
	return items, rows.Err()
}

func (r *Repository) Conflicts(ctx context.Context, tripID int64, limit, offset int) ([]Conflict, error) {
	rows, err := r.pool.Query(ctx, `SELECT a.id,b.id,
		GREATEST(a.starts_at,b.starts_at),LEAST(a.ends_at,b.ends_at)
		FROM itinerary_items a JOIN itinerary_items b ON a.trip_id=b.trip_id AND a.id<b.id
		WHERE a.trip_id=$1 AND a.starts_at<b.ends_at AND b.starts_at<a.ends_at
		AND `+fmt.Sprintf(notStay, "a")+` AND `+fmt.Sprintf(notStay, "b")+`
		ORDER BY GREATEST(a.starts_at,b.starts_at),a.id,b.id LIMIT $2 OFFSET $3`, tripID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]Conflict, 0)
	for rows.Next() {
		var c Conflict
		if err := rows.Scan(&c.ActivityIDs[0], &c.ActivityIDs[1], &c.OverlapStartsAt, &c.OverlapEndsAt); err != nil {
			return nil, err
		}
		c.OverlapStartsAt, c.OverlapEndsAt = c.OverlapStartsAt.UTC(), c.OverlapEndsAt.UTC()
		result = append(result, c)
	}
	return result, rows.Err()
}
func (r *Repository) Get(ctx context.Context, tripID, id int64) (Activity, error) {
	return scan(r.pool.QueryRow(ctx, "SELECT "+columns+" FROM itinerary_items i LEFT JOIN places p ON p.id=i.place_id WHERE i.trip_id=$1 AND i.id=$2", tripID, id))
}
func (r *Repository) List(ctx context.Context, tripID int64, limit, offset int, from, before *time.Time) ([]Activity, error) {
	var exists bool
	if err := r.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM trips WHERE id=$1)", tripID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, apperror.ErrNotFound
	}
	rows, err := r.pool.Query(ctx, "SELECT "+columns+" FROM itinerary_items i LEFT JOIN places p ON p.id=i.place_id WHERE i.trip_id=$1 AND ($4::timestamptz IS NULL OR i.starts_at >= $4) AND ($5::timestamptz IS NULL OR i.starts_at < $5) ORDER BY i.starts_at,i.id LIMIT $2 OFFSET $3", tripID, limit, offset, from, before)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Activity, error) { return scan(row) })
}
func (r *Repository) Update(ctx context.Context, tripID, id int64, in Input) (Activity, error) {
	var checklistJSON []byte
	if in.Checklist != nil {
		var err error
		checklistJSON, err = json.Marshal(in.Checklist)
		if err != nil {
			return Activity{}, err
		}
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Activity{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := memberships.LockRole(ctx, tx, in.ActorID, tripID, memberships.RoleOwner, memberships.RoleEditor); err != nil {
		return Activity{}, err
	}
	window, err := checkWindowLocked(ctx, tx, tripID, in)
	if err != nil {
		return Activity{}, err
	}
	if previous, err := previousPlan(ctx, tx, in.ActorID, tripID, id, in); err != nil {
		return Activity{}, err
	} else if previous != nil {
		return *previous, nil
	}
	var current int64
	var startsAt, endsAt time.Time
	err = tx.QueryRow(ctx, "SELECT version,starts_at,ends_at FROM itinerary_items WHERE trip_id=$1 AND id=$2 FOR UPDATE", tripID, id).Scan(&current, &startsAt, &endsAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Activity{}, apperror.ErrNotFound
	}
	if err != nil {
		return Activity{}, err
	}
	if current != in.Version {
		return Activity{}, fmt.Errorf("%w: this activity changed; reload the latest activity before saving", apperror.ErrConflict)
	}
	// Other edits still save when the activity already overlaps another.
	if !startsAt.Equal(in.StartsAt) || !endsAt.Equal(in.EndsAt) || len(in.MoveActivities) > 0 {
		if err := reschedule(ctx, tx, tripID, id, in, window); err != nil {
			return Activity{}, err
		}
	}
	a, err := scan(tx.QueryRow(ctx, `WITH saved AS (UPDATE itinerary_items SET title=$3, starts_at=$4, ends_at=$5, time_zone=$6,
		notes=$7,place_id=$8,category=COALESCE($9::text,category),checklist=COALESCE($10::jsonb,checklist),version=version+1,updated_at=now() WHERE trip_id=$1 AND id=$2 RETURNING *)
		SELECT `+columns+` FROM saved i LEFT JOIN places p ON p.id=i.place_id`, tripID, id, in.Title, in.StartsAt, in.EndsAt, in.TimeZone, in.Notes, in.PlaceID, in.Category, checklistJSON))
	if err != nil {
		return Activity{}, err
	}
	if err := finishPlan(ctx, tx, in.ActorID, tripID, id, in, a); err != nil {
		return Activity{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Activity{}, err
	}
	return a, nil
}
func (r *Repository) Delete(ctx context.Context, actor, tripID, id int64) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := memberships.LockRole(ctx, tx, actor, tripID, memberships.RoleOwner, memberships.RoleEditor); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, "DELETE FROM itinerary_items WHERE trip_id=$1 AND id=$2", tripID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperror.ErrNotFound
	}
	return tx.Commit(ctx)
}
