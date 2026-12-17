package templates

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/memberships"
)

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

const columns = "id, author_user_id, source_trip_id, name, description, destination, destination_place_id, time_zone, day_count, group_size, visibility, created_at, updated_at"

func scan(row pgx.Row, withContent bool) (Template, error) {
	var t Template
	var content []byte
	dest := []any{&t.ID, &t.AuthorUserID, &t.SourceTripID, &t.Name, &t.Description, &t.Destination, &t.DestinationPlaceID, &t.TimeZone, &t.DayCount, &t.GroupSize, &t.Visibility, &t.CreatedAt, &t.UpdatedAt}
	if withContent {
		dest = append(dest, &content)
	}
	err := row.Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, apperror.ErrNotFound
	}
	if err != nil {
		return t, err
	}
	if withContent {
		t.Content = &Content{}
		if err := json.Unmarshal(content, t.Content); err != nil {
			return t, err
		}
	}
	t.CreatedAt, t.UpdatedAt = t.CreatedAt.UTC(), t.UpdatedAt.UTC()
	return t, nil
}

// Source reads everything a template copies, under the trip lock, after
// checking the actor may edit the trip (hidden trips stay 404).
func (r *Repository) Source(ctx context.Context, actor, tripID int64) (Source, error) {
	// Read committed: LockRole holds the trip row, so itinerary and prep writers wait for us.
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Source{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := memberships.LockRole(ctx, tx, actor, tripID, memberships.RoleOwner, memberships.RoleEditor); err != nil {
		return Source{}, err
	}
	src := Source{TripID: tripID}
	if err := tx.QueryRow(ctx, `SELECT name, destination, destination_place_id, time_zone,
		to_char(start_date,'YYYY-MM-DD'), to_char(end_date,'YYYY-MM-DD'),
		1 + (SELECT count(*) FROM trip_members m WHERE m.trip_id=t.id AND m.role <> 'viewer')
		FROM trips t WHERE id=$1`, tripID).Scan(&src.Name, &src.Destination, &src.DestinationPlaceID, &src.TimeZone, &src.StartDate, &src.EndDate, &src.GroupSize); err != nil {
		return Source{}, err
	}

	rows, err := tx.Query(ctx, `SELECT i.id, i.title, i.category, i.starts_at, i.ends_at, i.checklist,
		CASE WHEN p.id IS NULL THEN NULL ELSE jsonb_build_object(
		'id',p.id,'provider',p.provider,'provider_place_id',p.provider_place_id,'name',p.name,'address',p.address,
		'latitude',p.latitude,'longitude',p.longitude,'time_zone',p.time_zone,'kind',p.kind,'refreshed_at',p.refreshed_at,
		'created_at',p.created_at,'updated_at',p.updated_at) END
		FROM itinerary_items i LEFT JOIN places p ON p.id=i.place_id WHERE i.trip_id=$1 ORDER BY i.starts_at, i.id`, tripID)
	if err != nil {
		return Source{}, err
	}
	src.Activities, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (SourceActivity, error) {
		var a SourceActivity
		var checklistJSON, placeJSON []byte
		if err := row.Scan(&a.ID, &a.Title, &a.Category, &a.StartsAt, &a.EndsAt, &checklistJSON, &placeJSON); err != nil {
			return a, err
		}
		var checklist []struct{ Text string }
		if err := json.Unmarshal(checklistJSON, &checklist); err != nil {
			return a, err
		}
		for _, item := range checklist {
			a.Checklist = append(a.Checklist, item.Text)
		}
		if placeJSON != nil {
			if err := json.Unmarshal(placeJSON, &a.Place); err != nil {
				return a, err
			}
		}
		return a, nil
	})
	if err != nil {
		return Source{}, err
	}

	rows, err = tx.Query(ctx, `SELECT id, title, kind, activity_id, to_char(task_date,'YYYY-MM-DD')
		FROM prep_tasks WHERE trip_id=$1 ORDER BY task_date NULLS LAST, id`, tripID)
	if err != nil {
		return Source{}, err
	}
	src.Prep, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (SourcePrep, error) {
		var p SourcePrep
		return p, row.Scan(&p.ID, &p.Title, &p.Kind, &p.ActivityID, &p.Date)
	})
	if err != nil {
		return Source{}, err
	}

	// Only shared (group) costs tied to an activity or prep task: no payers, shares or personal records.
	rows, err = tx.Query(ctx, `SELECT description, currency, amount_minor::text, amount_basis, activity_id, prep_task_id
		FROM expenses WHERE trip_id=$1 AND deleted_at IS NULL AND (activity_id IS NOT NULL OR prep_task_id IS NOT NULL)
		ORDER BY id`, tripID)
	if err != nil {
		return Source{}, err
	}
	src.Costs, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (SourceCost, error) {
		var c SourceCost
		return c, row.Scan(&c.Description, &c.Currency, &c.Amount, &c.Basis, &c.ActivityID, &c.PrepTaskID)
	})
	if err != nil {
		return Source{}, err
	}
	return src, tx.Commit(ctx)
}

func (r *Repository) Create(ctx context.Context, actor int64, t Template) (Template, error) {
	content, err := json.Marshal(t.Content)
	if err != nil {
		return Template{}, err
	}
	saved, err := scan(r.pool.QueryRow(ctx, `INSERT INTO trip_templates
		(author_user_id, source_trip_id, name, description, destination, destination_place_id, time_zone, day_count, group_size, visibility, content)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::jsonb) RETURNING `+columns+`, content`,
		actor, t.SourceTripID, t.Name, t.Description, t.Destination, t.DestinationPlaceID, t.TimeZone, t.DayCount, t.GroupSize, t.Visibility, content), true)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return Template{}, apperror.ErrNotFound // the trip was deleted while saving
	}
	return saved, err
}

func (r *Repository) List(ctx context.Context, actor int64, limit, offset int) ([]Template, error) {
	rows, err := r.pool.Query(ctx, "SELECT "+columns+" FROM trip_templates WHERE author_user_id=$1 ORDER BY id DESC LIMIT $2 OFFSET $3", actor, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Template, error) { return scan(row, false) })
}

// Get, Update and Delete see only the actor's own templates; others are 404.
func (r *Repository) Get(ctx context.Context, actor, id int64) (Template, error) {
	return scan(r.pool.QueryRow(ctx, "SELECT "+columns+", content FROM trip_templates WHERE id=$1 AND author_user_id=$2", id, actor), true)
}

func (r *Repository) Update(ctx context.Context, actor, id int64, in SaveInput) (Template, error) {
	return scan(r.pool.QueryRow(ctx, "UPDATE trip_templates SET name=$3, description=$4, updated_at=now() WHERE id=$1 AND author_user_id=$2 RETURNING "+columns+", content", id, actor, in.Name, in.Description), true)
}

func (r *Repository) Delete(ctx context.Context, actor, id int64) error {
	tag, err := r.pool.Exec(ctx, "DELETE FROM trip_templates WHERE id=$1 AND author_user_id=$2", id, actor)
	if err == nil && tag.RowsAffected() == 0 {
		return apperror.ErrNotFound
	}
	return err
}

// CreateTrip inserts the trip, its activities and its unassigned prep tasks together.
// Places that no longer exist are dropped rather than failing the whole trip.
func (r *Repository) CreateTrip(ctx context.Context, actor int64, trip NewTrip) (int64, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var tripID int64
	if err := tx.QueryRow(ctx, `INSERT INTO trips (owner_user_id, name, destination, start_date, end_date, time_zone, destination_place_id, source_template_id)
		VALUES ($1,$2,$3,$4::text::date,$5::text::date,$6,(SELECT id FROM places WHERE id=$7),$8) RETURNING id`,
		actor, trip.Name, trip.Destination, trip.StartDate, trip.EndDate, trip.TimeZone, trip.DestinationPlaceID, trip.TemplateID).Scan(&tripID); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return 0, apperror.ErrNotFound // the template was deleted while starting the trip
		}
		return 0, err
	}
	activityIDs := make([]int64, len(trip.Activities))
	for i, a := range trip.Activities {
		checklist := make([]map[string]any, 0, len(a.Checklist))
		for _, text := range a.Checklist {
			checklist = append(checklist, map[string]any{"text": text, "done": false})
		}
		checklistJSON, err := json.Marshal(checklist)
		if err != nil {
			return 0, err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO itinerary_items (created_by_user_id, trip_id, title, starts_at, ends_at, time_zone, notes, place_id, category, checklist)
			VALUES ($1,$2,$3,$4,$5,$6,'',(SELECT id FROM places WHERE id=$7),$8,$9::jsonb) RETURNING id`,
			actor, tripID, a.Title, a.StartsAt, a.EndsAt, trip.TimeZone, a.PlaceID, a.Category, checklistJSON).Scan(&activityIDs[i]); err != nil {
			return 0, err
		}
	}
	for _, p := range trip.Prep {
		var activityID *int64
		if p.ActivityRef != nil && *p.ActivityRef >= 0 && *p.ActivityRef < len(activityIDs) {
			activityID = &activityIDs[*p.ActivityRef]
		}
		if _, err := tx.Exec(ctx, `INSERT INTO prep_tasks (trip_id, created_by_user_id, title, kind, activity_id, task_date)
			VALUES ($1,$2,$3,$4,$5,$6::text::date)`, tripID, actor, p.Title, p.Kind, activityID, p.Date); err != nil {
			return 0, err
		}
	}
	return tripID, tx.Commit(ctx)
}
