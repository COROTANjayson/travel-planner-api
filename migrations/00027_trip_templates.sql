-- +goose Up
-- A template is a frozen, people-free copy of a trip's plan. Content is JSON
-- because it is only ever read whole; editing the source trip never changes it.
CREATE TABLE trip_templates (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    author_user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_trip_id BIGINT REFERENCES trips(id) ON DELETE SET NULL,
    name TEXT NOT NULL CHECK (length(trim(name)) > 0 AND octet_length(name) <= 800),
    description TEXT NOT NULL DEFAULT '' CHECK (octet_length(description) <= 2000),
    destination TEXT NOT NULL CHECK (length(trim(destination)) > 0 AND octet_length(destination) <= 300),
    destination_place_id BIGINT REFERENCES places(id) ON DELETE SET NULL,
    time_zone TEXT NOT NULL CHECK (length(time_zone) > 0),
    day_count INT NOT NULL CHECK (day_count BETWEEN 1 AND 3660),
    group_size INT NOT NULL CHECK (group_size >= 1),
    visibility TEXT NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'public')),
    content JSONB NOT NULL CHECK (jsonb_typeof(content) = 'object'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX trip_templates_author_idx ON trip_templates (author_user_id, id DESC);

ALTER TABLE trips ADD COLUMN source_template_id BIGINT REFERENCES trip_templates(id) ON DELETE SET NULL;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM trip_templates) THEN
        RAISE EXCEPTION 'Trip templates exist; preserve them before downgrading';
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE trips DROP COLUMN source_template_id;
DROP TABLE trip_templates;
