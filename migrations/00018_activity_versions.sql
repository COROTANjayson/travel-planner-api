-- +goose Up
-- Optimistic concurrency: a save must name the version it read.
ALTER TABLE itinerary_items ADD COLUMN version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0);

-- +goose Down
ALTER TABLE itinerary_items DROP COLUMN version;
