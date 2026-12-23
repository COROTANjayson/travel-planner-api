package memberships

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/auth"
	"travel-planner/travel-planner-api/internal/expenses"
)

func scanJoinLink(row pgx.Row) (JoinLink, error) {
	var link JoinLink
	err := row.Scan(&link.Role, &link.nonce, &link.hash, &link.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return link, apperror.ErrNotFound
	}
	link.ExpiresAt = link.ExpiresAt.UTC()
	return link, err
}

// JoinLink returns the trip's active, unexpired code.
func (r *Repository) JoinLink(ctx context.Context, tripID int64, now time.Time) (JoinLink, error) {
	return scanJoinLink(r.pool.QueryRow(ctx, `SELECT role,nonce,token_hash,expires_at FROM trip_join_links
		WHERE trip_id=$1 AND revoked_at IS NULL AND expires_at>$2`, tripID, now))
}

func (r *Repository) CreateJoinLink(ctx context.Context, ownerUserID, tripID int64, role Role, nonce, hash []byte, expiresAt time.Time) (JoinLink, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return JoinLink{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := LockRole(ctx, tx, ownerUserID, tripID, RoleOwner); err != nil {
		return JoinLink{}, err
	}
	// Revoke every unrevoked code, including expired ones the unique index still counts.
	if _, err := tx.Exec(ctx, "UPDATE trip_join_links SET revoked_at=now() WHERE trip_id=$1 AND revoked_at IS NULL", tripID); err != nil {
		return JoinLink{}, err
	}
	link, err := scanJoinLink(tx.QueryRow(ctx, `INSERT INTO trip_join_links (trip_id,role,nonce,token_hash,created_by_user_id,expires_at)
		VALUES ($1,$2,$3,$4,$5,$6) RETURNING role,nonce,token_hash,expires_at`, tripID, role, nonce, hash, ownerUserID, expiresAt))
	if err != nil {
		return JoinLink{}, err
	}
	return link, tx.Commit(ctx)
}

// UpdateJoinLinkRole keeps the token so a shared or printed QR still works.
func (r *Repository) UpdateJoinLinkRole(ctx context.Context, ownerUserID, tripID int64, role Role, now time.Time) (JoinLink, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return JoinLink{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := LockRole(ctx, tx, ownerUserID, tripID, RoleOwner); err != nil {
		return JoinLink{}, err
	}
	link, err := scanJoinLink(tx.QueryRow(ctx, `UPDATE trip_join_links SET role=$2
		WHERE trip_id=$1 AND revoked_at IS NULL AND expires_at>$3 RETURNING role,nonce,token_hash,expires_at`, tripID, role, now))
	if err != nil {
		return JoinLink{}, err
	}
	return link, tx.Commit(ctx)
}

func (r *Repository) JoinPreview(ctx context.Context, tokenHash []byte, now time.Time) (JoinPreview, error) {
	var p JoinPreview
	err := r.pool.QueryRow(ctx, `
		SELECT t.id,t.name,t.destination,to_char(t.start_date,'YYYY-MM-DD'),to_char(t.end_date,'YYYY-MM-DD'),t.time_zone,
			COALESCE(NULLIF(trim(u.display_name),''),'The trip owner'),
			1+(SELECT count(*) FROM trip_members tm WHERE tm.trip_id=t.id),
			l.role,l.expires_at,l.nonce
		FROM trip_join_links l
		JOIN trips t ON t.id=l.trip_id
		JOIN users u ON u.id=t.owner_user_id
		WHERE l.token_hash=$1 AND l.revoked_at IS NULL AND l.expires_at>$2`, tokenHash, now).
		Scan(&p.TripID, &p.TripName, &p.Destination, &p.StartDate, &p.EndDate, &p.TimeZone, &p.InviterName, &p.TravelerCount, &p.Role, &p.ExpiresAt, &p.nonce)
	if errors.Is(err, pgx.ErrNoRows) {
		return JoinPreview{}, apperror.ErrNotFound
	}
	p.ExpiresAt = p.ExpiresAt.UTC()
	return p, err
}

// JoinByLink is idempotent: an owner or existing member gets their own participant back, role untouched.
func (r *Repository) JoinByLink(ctx context.Context, user auth.User, tokenHash []byte, now time.Time) (Participant, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Participant{}, err
	}
	defer tx.Rollback(ctx)
	var tripID int64
	if err := tx.QueryRow(ctx, "SELECT trip_id FROM trip_join_links WHERE token_hash=$1", tokenHash).Scan(&tripID); errors.Is(err, pgx.ErrNoRows) {
		return Participant{}, apperror.ErrNotFound
	} else if err != nil {
		return Participant{}, err
	}
	// Same lock order as invitation acceptance: trip row first, then the link.
	var ownerUserID int64
	if err := tx.QueryRow(ctx, "SELECT owner_user_id FROM trips WHERE id=$1 FOR UPDATE", tripID).Scan(&ownerUserID); err != nil {
		return Participant{}, apperror.ErrNotFound
	}
	var role Role
	var expiresAt time.Time
	var revokedAt *time.Time
	if err := tx.QueryRow(ctx, "SELECT role,expires_at,revoked_at FROM trip_join_links WHERE token_hash=$1 FOR UPDATE", tokenHash).
		Scan(&role, &expiresAt, &revokedAt); err != nil {
		return Participant{}, apperror.ErrNotFound
	}
	if revokedAt != nil || !expiresAt.After(now) {
		return Participant{}, apperror.ErrNotFound
	}
	joined, err := tx.Exec(ctx, `INSERT INTO trip_members (trip_id,user_id,role)
		SELECT $1::bigint,$2::bigint,$3::text WHERE $2::bigint<>$4::bigint ON CONFLICT (trip_id,user_id) DO NOTHING`, tripID, user.ID, role, ownerUserID)
	if err != nil {
		return Participant{}, err
	}
	// A pending email invitation for this person is now moot.
	if _, err := tx.Exec(ctx, `UPDATE trip_invitations SET accepted_at=$3,accepted_by_user_id=$2,updated_at=$3
		WHERE trip_id=$1 AND email=$4 AND accepted_at IS NULL AND revoked_at IS NULL AND declined_at IS NULL`,
		tripID, user.ID, now, strings.ToLower(strings.TrimSpace(*user.Email))); err != nil {
		return Participant{}, err
	}
	// A repeat visit adds nobody; re-splitting would only bump versions under open edits.
	if joined.RowsAffected() > 0 {
		if err := expenses.ResplitEstimates(ctx, tx, tripID); err != nil {
			return Participant{}, err
		}
	}
	member, err := participant(ctx, tx, tripID, user.ID)
	if err != nil {
		return Participant{}, err
	}
	return member, tx.Commit(ctx)
}
