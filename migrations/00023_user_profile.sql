-- +goose Up
-- name_customized stops the Auth0 token name from overwriting a name the user chose.
ALTER TABLE users
    ADD COLUMN avatar_url TEXT CHECK (char_length(avatar_url) <= 2048),
    ADD COLUMN name_customized BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
-- Drops saved profile photo URLs and custom-name markers.
ALTER TABLE users DROP COLUMN name_customized, DROP COLUMN avatar_url;
