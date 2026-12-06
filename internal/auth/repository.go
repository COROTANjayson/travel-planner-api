package auth

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store interface {
	GetOrCreate(context.Context, string, *string, bool, string) (User, error)
}

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

const userColumns = "id, email, email_verified, display_name, avatar_url, created_at, updated_at"

// scanUser reads userColumns, then any extra returned columns into extra.
func scanUser(row pgx.Row, extra ...any) (User, error) {
	var user User
	err := row.Scan(append([]any{&user.ID, &user.Email, &user.EmailVerified, &user.DisplayName, &user.AvatarURL, &user.CreatedAt, &user.UpdatedAt}, extra...)...)
	user.CreatedAt = user.CreatedAt.UTC()
	user.UpdatedAt = user.UpdatedAt.UTC()
	return user, err
}

// GetOrCreate writes the user row only when the profile changed; every request calls it.
// A blank name never replaces a known one, since not every token carries the name,
// and a name the user set through PATCH /me is never replaced by the token's.
func (r *Repository) GetOrCreate(ctx context.Context, subject string, email *string, emailVerified bool, displayName string) (User, error) {
	user, err := scanUser(r.pool.QueryRow(ctx, `
		INSERT INTO users (auth_subject, email, email_verified, display_name) VALUES ($1,$2,$3,$4)
		ON CONFLICT (auth_subject) DO UPDATE SET
			email=EXCLUDED.email,
			email_verified=EXCLUDED.email_verified,
			display_name=CASE WHEN users.name_customized THEN users.display_name ELSE COALESCE(NULLIF(EXCLUDED.display_name,''),users.display_name) END,
			updated_at=now()
		WHERE users.email IS DISTINCT FROM EXCLUDED.email OR users.email_verified IS DISTINCT FROM EXCLUDED.email_verified
			OR (NOT users.name_customized AND EXCLUDED.display_name<>'' AND users.display_name<>EXCLUDED.display_name)
		RETURNING `+userColumns, subject, email, emailVerified, displayName))
	if errors.Is(err, pgx.ErrNoRows) {
		return scanUser(r.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE auth_subject=$1`, subject))
	}
	return user, err
}

// UpdateDisplayName saves a name the user chose; sign-in no longer replaces it.
func (r *Repository) UpdateDisplayName(ctx context.Context, userID int64, displayName string) (User, error) {
	return scanUser(r.pool.QueryRow(ctx, `
		UPDATE users SET display_name=$2, name_customized=true, updated_at=now()
		WHERE id=$1 RETURNING `+userColumns, userID, displayName))
}

// SetAvatar replaces the photo (nil url and fileID remove it) and returns the replaced
// ImageKit file ID. The row lock makes concurrent uploads each see the one before.
func (r *Repository) SetAvatar(ctx context.Context, userID int64, url, fileID *string) (User, *string, error) {
	var previous *string
	user, err := scanUser(r.pool.QueryRow(ctx, `
		WITH old AS (SELECT avatar_file_id AS previous FROM users WHERE id=$1 FOR UPDATE)
		UPDATE users SET avatar_url=$2, avatar_file_id=$3, updated_at=now() FROM old
		WHERE id=$1 RETURNING `+userColumns+`, old.previous`, userID, url, fileID), &previous)
	return user, previous, err
}
