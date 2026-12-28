package prep

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/memberships"
)

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

// takingPart lists who takes part in Prep on a trip: the owner and non-viewer
// members. Counts and assignees are computed from it on every read, so removals,
// role changes and transfers need no Prep writes. trip is always a constant here.
func takingPart(trip string) string {
	return `(SELECT owner_user_id AS user_id FROM trips WHERE id=` + trip + `
		UNION SELECT user_id FROM trip_members WHERE trip_id=` + trip + ` AND role<>'viewer')`
}

var selectTask = `
	SELECT t.id,t.trip_id,t.created_by_user_id,t.title,t.kind,
		CASE WHEN a.id IS NULL THEN NULL ELSE jsonb_build_object('user_id',a.id,'display_name',a.display_name,'email',a.email) END,
		t.completed_at,
		CASE WHEN t.kind='everyone' THEN COALESCE((
			SELECT jsonb_agg(p.user_id ORDER BY p.user_id) FROM ` + takingPart("t.trip_id") + ` p
			WHERE EXISTS (SELECT 1 FROM prep_task_ticks k WHERE k.task_id=t.id AND k.user_id=p.user_id)), '[]'::jsonb)
			ELSE '[]'::jsonb END,
		CASE WHEN t.kind='everyone' THEN COALESCE((
			SELECT jsonb_agg(p.user_id ORDER BY p.user_id) FROM ` + takingPart("t.trip_id") + ` p
			WHERE NOT EXISTS (SELECT 1 FROM prep_task_ticks k WHERE k.task_id=t.id AND k.user_id=p.user_id)), '[]'::jsonb)
			ELSE '[]'::jsonb END,
		CASE WHEN i.id IS NULL THEN NULL ELSE jsonb_build_object('id',i.id,'title',i.title,'starts_at',i.starts_at) END,
		t.task_date::text,t.due_date::text,
		t.created_at,t.updated_at
	FROM prep_tasks t
	LEFT JOIN itinerary_items i ON i.id=t.activity_id
	LEFT JOIN users a ON a.id=t.assignee_user_id
		AND (t.completed_at IS NOT NULL OR a.id IN ` + takingPart("t.trip_id") + `)`

func scan(row pgx.Row) (Task, error) {
	var task Task
	var assignee, ready, waiting, activity []byte
	err := row.Scan(&task.ID, &task.TripID, &task.CreatedByUserID, &task.Title, &task.Kind, &assignee, &task.CompletedAt, &ready, &waiting, &activity, &task.Date, &task.DueDate, &task.CreatedAt, &task.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return task, apperror.ErrNotFound
	}
	if err != nil {
		return task, err
	}
	if assignee != nil {
		if err := json.Unmarshal(assignee, &task.Assignee); err != nil {
			return task, err
		}
	}
	if activity != nil {
		if err := json.Unmarshal(activity, &task.Activity); err != nil {
			return task, err
		}
		task.Activity.StartsAt = task.Activity.StartsAt.UTC()
	}
	if err := json.Unmarshal(ready, &task.ReadyUserIDs); err != nil {
		return task, err
	}
	if err := json.Unmarshal(waiting, &task.WaitingUserIDs); err != nil {
		return task, err
	}
	if task.CompletedAt != nil {
		completedAt := task.CompletedAt.UTC()
		task.CompletedAt = &completedAt
	}
	task.CreatedAt, task.UpdatedAt = task.CreatedAt.UTC(), task.UpdatedAt.UTC()
	return task, nil
}

func getTask(ctx context.Context, q taskQueries, tripID, id int64) (Task, error) {
	return scan(q.QueryRow(ctx, selectTask+` WHERE t.trip_id=$1 AND t.id=$2`, tripID, id))
}

// ponytail: returns every task unpaginated because only editors add them; add limit/offset if a trip ever reaches hundreds.
func (r *Repository) List(ctx context.Context, tripID int64) ([]Task, error) {
	rows, err := r.pool.Query(ctx, selectTask+` WHERE t.trip_id=$1 ORDER BY t.id`, tripID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Task, error) { return scan(row) })
}

// Create inserts a task. With a request key, a retry with the same body returns
// the first task and a different body under the same key is a conflict.
func (r *Repository) create(ctx context.Context, tx pgx.Tx, userID, tripID int64, in CreateInput, key string, hash []byte) (Task, bool, error) {
	if key == "" {
		hash = nil
	} else if task, found, err := byKey(ctx, tx, userID, tripID, key, hash); found || err != nil {
		return task, false, err
	}
	var id int64
	err := tx.QueryRow(ctx, `
		INSERT INTO prep_tasks (trip_id,created_by_user_id,title,kind,assignee_user_id,activity_id,task_date,due_date,idempotency_key,request_hash)
		SELECT $1::bigint,$2::bigint,$3::text,$4::text,$5::bigint,$6::bigint,$7::text::date,$10::text::date,NULLIF($8::text,''),$9::bytea
		WHERE ($5::bigint IS NULL OR $5::bigint IN `+takingPart("$1::bigint")+`)
			AND ($6::bigint IS NULL OR EXISTS (SELECT 1 FROM itinerary_items WHERE id=$6::bigint AND trip_id=$1::bigint))
			AND ($7::text::date IS NULL OR EXISTS (SELECT 1 FROM trips WHERE id=$1::bigint AND $7::text::date BETWEEN start_date AND end_date))
		RETURNING id`, tripID, userID, in.Title, in.Kind, in.AssigneeUserID, in.ActivityID, in.Date, key, hash, in.DueDate).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Task{}, false, fmt.Errorf("%w: assignee must be on this trip and not a viewer, and activity and date must fall within this trip", apperror.ErrInvalid)
	}
	if err != nil {
		return Task{}, false, foreignKeyNotFound(err)
	}
	task, err := getTask(ctx, tx, tripID, id)
	return task, true, err
}

func byKey(ctx context.Context, q taskQueries, userID, tripID int64, key string, hash []byte) (Task, bool, error) {
	var id int64
	var original []byte
	err := q.QueryRow(ctx, `SELECT id,request_hash FROM prep_tasks WHERE trip_id=$1 AND created_by_user_id=$2 AND idempotency_key=$3`, tripID, userID, key).Scan(&id, &original)
	if errors.Is(err, pgx.ErrNoRows) {
		return Task{}, false, nil
	}
	if err != nil {
		return Task{}, false, err
	}
	if !bytes.Equal(original, hash) {
		return Task{}, true, fmt.Errorf("%w: this submission key was already used for a different task", apperror.ErrConflict)
	}
	task, err := getTask(ctx, q, tripID, id)
	return task, true, err
}

// Update accepts an unchanged date even if the trip has since moved away from it,
// so a stale date doesn't block other edits. A new date must be one of the trip's days.
func (r *Repository) Update(ctx context.Context, actor, tripID, id int64, in UpdateInput) (Task, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := memberships.LockRole(ctx, tx, actor, tripID, memberships.RoleOwner, memberships.RoleEditor); err != nil {
		return Task{}, err
	}
	// A kind switch drops the old kind's progress so the task starts over.
	if in.Kind != nil {
		if _, err := tx.Exec(ctx, `
			DELETE FROM prep_task_ticks k USING prep_tasks t
			WHERE t.trip_id=$1 AND t.id=$2 AND k.task_id=t.id AND t.kind<>$3`, tripID, id, *in.Kind); err != nil {
			return Task{}, err
		}
	}
	tag, err := tx.Exec(ctx, `
		UPDATE prep_tasks SET title=$3,activity_id=$4,task_date=$5::text::date,due_date=$7::text::date,updated_at=now(),
			kind=COALESCE($6::text,kind),
			assignee_user_id=CASE WHEN COALESCE($6::text,kind)=kind THEN assignee_user_id END,
			completed_at=CASE WHEN COALESCE($6::text,kind)=kind THEN completed_at END
		WHERE trip_id=$1 AND id=$2
			AND ($4::bigint IS NULL OR EXISTS (SELECT 1 FROM itinerary_items WHERE id=$4::bigint AND trip_id=$1))
			AND ($5::text::date IS NULL OR task_date=$5::text::date
				OR EXISTS (SELECT 1 FROM trips x WHERE x.id=$1 AND $5::text::date BETWEEN x.start_date AND x.end_date))`, tripID, id, in.Title, in.ActivityID, in.Date, in.Kind, in.DueDate)
	if err != nil {
		return Task{}, foreignKeyNotFound(err)
	}
	if tag.RowsAffected() == 0 {
		if _, err := readState(ctx, tx, tripID, id); err != nil {
			return Task{}, err
		}
		return Task{}, fmt.Errorf("%w: activity and date must fall within this trip", apperror.ErrInvalid)
	}
	// The task's expenses follow its activity. Amounts and payments stay as they
	// are; the version bump makes edits from before the move fail as stale.
	if _, err := tx.Exec(ctx, `
		UPDATE expenses e SET activity_id=t.activity_id,activity_name=COALESCE(i.title,''),version=e.version+1,updated_at=now()
		FROM prep_tasks t LEFT JOIN itinerary_items i ON i.id=t.activity_id
		WHERE t.id=$1 AND e.prep_task_id=t.id AND e.deleted_at IS NULL AND e.activity_id IS DISTINCT FROM t.activity_id`, id); err != nil {
		return Task{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Task{}, err
	}
	return getTask(ctx, r.pool, tripID, id)
}

// Delete detaches the task's expenses (ON DELETE SET NULL keeps them, their
// activity and the task's title) and advances their versions.
func (r *Repository) Delete(ctx context.Context, actor, tripID, id int64) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := memberships.LockRole(ctx, tx, actor, tripID, memberships.RoleOwner, memberships.RoleEditor); err != nil {
		return err
	}
	// Match task edits and expense writes: lock the task before its expenses.
	if err := tx.QueryRow(ctx, `SELECT id FROM prep_tasks WHERE trip_id=$1 AND id=$2 FOR UPDATE`, tripID, id).Scan(&id); errors.Is(err, pgx.ErrNoRows) {
		return apperror.ErrNotFound
	} else if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE expenses SET version=version+1,updated_at=now() WHERE prep_task_id=$1 AND trip_id=$2`, id, tripID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM prep_tasks WHERE trip_id=$1 AND id=$2`, tripID, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) assign(ctx context.Context, tx pgx.Tx, tripID, id int64, assignee *int64) error {
	tag, err := tx.Exec(ctx, `
		UPDATE prep_tasks t SET assignee_user_id=$3,updated_at=now()
		WHERE t.trip_id=$1 AND t.id=$2 AND t.kind='one_person' AND t.completed_at IS NULL
			AND ($3::bigint IS NULL OR $3::bigint IN `+takingPart("$1")+`)`, tripID, id, assignee)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	state, err := readState(ctx, tx, tripID, id)
	if err != nil {
		return err
	}
	switch {
	case state.kind != KindOnePerson:
		return notOnePerson()
	case state.completed:
		return finished()
	}
	return ineligibleAssignee()
}

// Claim treats a task whose assignee no longer takes part as open, or it could
// never be claimed again after they leave.
func (r *Repository) claim(ctx context.Context, tx pgx.Tx, userID, tripID, id int64) error {
	tag, err := tx.Exec(ctx, `
		UPDATE prep_tasks t SET assignee_user_id=$3,updated_at=now()
		WHERE t.trip_id=$1 AND t.id=$2 AND t.kind='one_person' AND t.completed_at IS NULL
			AND (t.assignee_user_id IS NULL OR t.assignee_user_id NOT IN `+takingPart("$1")+`)`, tripID, id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	state, err := readState(ctx, tx, tripID, id)
	if err != nil {
		return err
	}
	if state.kind != KindOnePerson {
		return notOnePerson()
	}
	if state.assignee != nil && *state.assignee == userID {
		return nil
	}
	return fmt.Errorf("%w: this task is already taken", apperror.ErrConflict)
}

func (r *Repository) drop(ctx context.Context, tx pgx.Tx, userID, tripID, id int64) error {
	tag, err := tx.Exec(ctx, `
		UPDATE prep_tasks SET assignee_user_id=NULL,updated_at=now()
		WHERE trip_id=$1 AND id=$2 AND kind='one_person' AND completed_at IS NULL AND assignee_user_id=$3`, tripID, id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	state, err := readState(ctx, tx, tripID, id)
	if err != nil {
		return err
	}
	if state.kind != KindOnePerson {
		return notOnePerson()
	}
	return fmt.Errorf("%w: only your own unfinished task can be dropped", apperror.ErrConflict)
}

func (r *Repository) complete(ctx context.Context, tx pgx.Tx, userID, tripID, id int64) error {
	state, err := readState(ctx, tx, tripID, id)
	if err != nil {
		return err
	}
	if state.kind == KindEveryone {
		_, err := tx.Exec(ctx, `INSERT INTO prep_task_ticks (task_id,user_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, id, userID)
		return foreignKeyNotFound(err)
	}
	tag, err := tx.Exec(ctx, `
		UPDATE prep_tasks SET completed_at=now(),updated_at=now()
		WHERE trip_id=$1 AND id=$2 AND assignee_user_id=$3 AND completed_at IS NULL`, tripID, id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	state, err = readState(ctx, tx, tripID, id)
	if err != nil {
		return err
	}
	if state.completed && state.assignee != nil && *state.assignee == userID {
		return nil
	}
	return notYours()
}

func (r *Repository) reopen(ctx context.Context, tx pgx.Tx, userID, tripID, id int64, anyAssignee bool) error {
	state, err := readState(ctx, tx, tripID, id)
	if err != nil {
		return err
	}
	if state.kind == KindEveryone {
		_, err := tx.Exec(ctx, `DELETE FROM prep_task_ticks WHERE task_id=$1 AND user_id=$2`, id, userID)
		return err
	}
	tag, err := tx.Exec(ctx, `
		UPDATE prep_tasks SET completed_at=NULL,updated_at=now()
		WHERE trip_id=$1 AND id=$2 AND completed_at IS NOT NULL AND (assignee_user_id=$3 OR $4)`, tripID, id, userID, anyAssignee)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	state, err = readState(ctx, tx, tripID, id)
	if err != nil {
		return err
	}
	if !state.completed {
		return nil
	}
	return notYours()
}

type taskState struct {
	kind      Kind
	assignee  *int64
	completed bool
}

// readState reads a task's raw columns to explain why a conditional write changed
// nothing, or to choose the write for its kind. A missing task is ErrNotFound.
func readState(ctx context.Context, q taskQueries, tripID, id int64) (taskState, error) {
	var state taskState
	err := q.QueryRow(ctx, `SELECT kind,assignee_user_id,completed_at IS NOT NULL FROM prep_tasks WHERE trip_id=$1 AND id=$2`, tripID, id).Scan(&state.kind, &state.assignee, &state.completed)
	if errors.Is(err, pgx.ErrNoRows) {
		return state, apperror.ErrNotFound
	}
	return state, err
}

// foreignKeyNotFound maps a task or trip deleted mid-request to its usual 404.
func foreignKeyNotFound(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return apperror.ErrNotFound
	}
	return err
}

func ineligibleAssignee() error {
	return fmt.Errorf("%w: assignee must be on this trip and not a viewer", apperror.ErrInvalid)
}

func notOnePerson() error {
	return fmt.Errorf("%w: only one-person tasks have an assignee", apperror.ErrInvalid)
}

func finished() error {
	return fmt.Errorf("%w: reopen this task before reassigning it", apperror.ErrConflict)
}

func notYours() error {
	return fmt.Errorf("%w: this task is assigned to someone else", apperror.ErrConflict)
}

type taskQueries interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func (r *Repository) write(ctx context.Context, actor, trip int64, editor bool, f func(pgx.Tx, memberships.Role) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	allowed := []memberships.Role{memberships.RoleOwner, memberships.RoleEditor}
	if !editor {
		allowed = append(allowed, memberships.RoleMember)
	}
	role, err := memberships.LockRole(ctx, tx, actor, trip, allowed...)
	if err != nil {
		return err
	}
	if err := f(tx, role); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (r *Repository) Create(ctx context.Context, actor, trip int64, in CreateInput, key string, hash []byte) (task Task, created bool, err error) {
	err = r.write(ctx, actor, trip, true, func(tx pgx.Tx, _ memberships.Role) error {
		var e error
		task, created, e = r.create(ctx, tx, actor, trip, in, key, hash)
		return e
	})
	return
}
func (r *Repository) Assign(ctx context.Context, actor, trip, id int64, assignee *int64) error {
	return r.write(ctx, actor, trip, true, func(tx pgx.Tx, _ memberships.Role) error { return r.assign(ctx, tx, trip, id, assignee) })
}
func (r *Repository) Claim(ctx context.Context, actor, trip, id int64) error {
	return r.write(ctx, actor, trip, false, func(tx pgx.Tx, _ memberships.Role) error { return r.claim(ctx, tx, actor, trip, id) })
}
func (r *Repository) Drop(ctx context.Context, actor, trip, id int64) error {
	return r.write(ctx, actor, trip, false, func(tx pgx.Tx, _ memberships.Role) error { return r.drop(ctx, tx, actor, trip, id) })
}
func (r *Repository) Complete(ctx context.Context, actor, trip, id int64) error {
	return r.write(ctx, actor, trip, false, func(tx pgx.Tx, _ memberships.Role) error { return r.complete(ctx, tx, actor, trip, id) })
}
func (r *Repository) Reopen(ctx context.Context, actor, trip, id int64) error {
	return r.write(ctx, actor, trip, false, func(tx pgx.Tx, role memberships.Role) error {
		return r.reopen(ctx, tx, actor, trip, id, role == memberships.RoleOwner || role == memberships.RoleEditor)
	})
}
