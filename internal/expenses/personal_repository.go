package expenses

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"travel-planner/travel-planner-api/internal/apperror"
)

const personalSQL = `SELECT id,trip_id,created_by_user_id,COALESCE(activity_id,0),activity_name,activity_category,description,currency,amount_minor::text,to_char(incurred_on,'YYYY-MM-DD'),version,created_at,updated_at FROM personal_expenses `

func scanPersonal(row pgx.Row) (PersonalRecord, error) {
	var p PersonalRecord
	err := row.Scan(&p.ID, &p.TripID, &p.CreatorID, &p.ActivityID, &p.ActivityName, &p.ActivityCategory, &p.Description, &p.Currency, &p.Amount, &p.Date, &p.Version, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, apperror.ErrNotFound
	}
	p.CreatedAt, p.UpdatedAt = p.CreatedAt.UTC(), p.UpdatedAt.UTC()
	return p, err
}

// Someone else's record reads exactly like a missing one, whatever the actor's role.
func getPersonal(ctx context.Context, q querier, actor, trip, id int64) (PersonalRecord, error) {
	return scanPersonal(q.QueryRow(ctx, personalSQL+`WHERE trip_id=$1 AND created_by_user_id=$2 AND id=$3 AND deleted_at IS NULL`, trip, actor, id))
}

func (r *Repository) GetPersonal(ctx context.Context, actor, trip, id int64) (PersonalRecord, error) {
	return getPersonal(ctx, r.pool, actor, trip, id)
}

func (r *Repository) ListPersonal(ctx context.Context, actor, trip int64, currency string, limit, offset int) ([]PersonalRecord, error) {
	rows, err := r.pool.Query(ctx, personalSQL+`WHERE trip_id=$1 AND created_by_user_id=$2 AND deleted_at IS NULL AND ($3='' OR currency=$3) ORDER BY incurred_on DESC,id DESC LIMIT $4 OFFSET $5`, trip, actor, currency, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []PersonalRecord{}
	for rows.Next() {
		record, err := scanPersonal(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, record)
	}
	return result, rows.Err()
}

func (r *Repository) SavePersonal(ctx context.Context, actor, trip, id int64, in PersonalInput, key string, hash []byte) (PersonalRecord, bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return PersonalRecord{}, false, err
	}
	defer tx.Rollback(ctx)
	if _, err := lockParticipants(ctx, tx, actor, trip); err != nil {
		return PersonalRecord{}, false, err
	}
	created := id == 0
	name := ""
	if created {
		var existing int64
		var originalHash []byte
		var deleted *time.Time
		err := tx.QueryRow(ctx, `SELECT id,request_hash,deleted_at FROM personal_expenses WHERE trip_id=$1 AND created_by_user_id=$2 AND idempotency_key=$3`, trip, actor, key).Scan(&existing, &originalHash, &deleted)
		if err == nil {
			if !bytes.Equal(hash, originalHash) || deleted != nil {
				return PersonalRecord{}, false, conflict("this submission key was already used; refresh before creating another record")
			}
			result, err := getPersonal(ctx, tx, actor, trip, existing)
			return result, false, err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return PersonalRecord{}, false, err
		}
	} else {
		old, err := getPersonal(ctx, tx, actor, trip, id)
		if err != nil {
			return PersonalRecord{}, false, err
		}
		if in.Version != old.Version {
			return PersonalRecord{}, false, conflict("this record changed; reload the latest record before saving")
		}
		name = old.ActivityName // Kept as the last title once the link is gone.
	}
	if in.ActivityID > 0 {
		err := tx.QueryRow(ctx, `SELECT title FROM itinerary_items WHERE trip_id=$1 AND id=$2 FOR SHARE`, trip, in.ActivityID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return PersonalRecord{}, false, invalid("activity must belong to this trip")
		}
		if err != nil {
			return PersonalRecord{}, false, err
		}
	}
	if created {
		err = tx.QueryRow(ctx, `INSERT INTO personal_expenses(trip_id,created_by_user_id,activity_id,activity_name,description,currency,amount_minor,incurred_on,idempotency_key,request_hash) VALUES($1,$2,NULLIF($3::bigint,0),$4,$5,$6,$7::text::bigint,$8::text::date,$9,$10) RETURNING id`, trip, actor, in.ActivityID, name, in.Description, in.Currency, in.Amount, in.Date, key, hash).Scan(&id)
	} else {
		_, err = tx.Exec(ctx, `UPDATE personal_expenses SET activity_id=NULLIF($4::bigint,0),activity_name=$5,description=$6,currency=$7,amount_minor=$8::text::bigint,incurred_on=$9::text::date,version=version+1,updated_at=now() WHERE trip_id=$1 AND created_by_user_id=$2 AND id=$3`, trip, actor, id, in.ActivityID, name, in.Description, in.Currency, in.Amount, in.Date)
	}
	if err != nil {
		return PersonalRecord{}, false, err
	}
	result, err := getPersonal(ctx, tx, actor, trip, id)
	if err != nil {
		return PersonalRecord{}, false, err
	}
	return result, created, tx.Commit(ctx)
}

func (r *Repository) DeletePersonal(ctx context.Context, actor, trip, id, version int64) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := lockParticipants(ctx, tx, actor, trip); err != nil {
		return err
	}
	old, err := getPersonal(ctx, tx, actor, trip, id)
	if err != nil {
		return err
	}
	if old.Version != version {
		return conflict("this record changed; reload before deleting")
	}
	if _, err := tx.Exec(ctx, `UPDATE personal_expenses SET deleted_at=now(),updated_at=now(),version=version+1 WHERE trip_id=$1 AND created_by_user_id=$2 AND id=$3`, trip, actor, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
