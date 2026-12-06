-- +goose Up
-- Same rule as 00020: names people type are limited in characters, not bytes.
ALTER TABLE users DROP CONSTRAINT users_display_name_check;
ALTER TABLE users ADD CONSTRAINT users_display_name_check CHECK (char_length(display_name) <= 200);

-- +goose Down
-- Fails if a saved name is now over 200 bytes; shorten it first.
ALTER TABLE users DROP CONSTRAINT users_display_name_check;
ALTER TABLE users ADD CONSTRAINT users_display_name_check CHECK (octet_length(display_name) <= 200);
