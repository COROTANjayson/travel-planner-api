-- +goose Up
-- An optional deadline. Unlike task_date it is not tied to the trip's days.
ALTER TABLE prep_tasks ADD COLUMN due_date DATE;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM prep_tasks WHERE due_date IS NOT NULL) THEN
        RAISE EXCEPTION 'Prep tasks have deadlines; preserve them before downgrading';
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE prep_tasks DROP COLUMN due_date;
