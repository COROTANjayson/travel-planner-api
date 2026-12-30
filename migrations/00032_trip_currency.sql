-- +goose Up
-- The currency new costs start in; set from the destination when a trip is created.
ALTER TABLE trips ADD COLUMN currency TEXT NOT NULL DEFAULT 'PHP' CHECK (currency ~ '^[A-Z]{3}$');

-- +goose Down
ALTER TABLE trips DROP COLUMN currency;
