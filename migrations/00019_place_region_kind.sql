-- +goose Up
-- Islands, provinces/states and regions can be trip destinations.
ALTER TABLE places DROP CONSTRAINT places_kind_check;
ALTER TABLE places ADD CONSTRAINT places_kind_check CHECK (kind IN ('city', 'country', 'region', 'other'));

-- +goose Down
UPDATE places SET kind = 'other' WHERE kind = 'region';
ALTER TABLE places DROP CONSTRAINT places_kind_check;
ALTER TABLE places ADD CONSTRAINT places_kind_check CHECK (kind IN ('city', 'country', 'other'));
