-- +goose Up
-- An expense may belong to a prep task. Deleting the task detaches the expense but
-- keeps the task's last title, like activity_name keeps a deleted activity's title.
ALTER TABLE expenses
    ADD COLUMN prep_task_id BIGINT REFERENCES prep_tasks(id) ON DELETE SET NULL,
    ADD COLUMN prep_task_name TEXT NOT NULL DEFAULT '';
CREATE INDEX expenses_prep_task_id_idx ON expenses (prep_task_id) WHERE prep_task_id IS NOT NULL;

-- +goose StatementBegin
CREATE FUNCTION expense_prep_task_title() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE expenses SET prep_task_name=NEW.title WHERE prep_task_id=NEW.id;
 RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER expense_prep_task_title AFTER UPDATE OF title ON prep_tasks FOR EACH ROW EXECUTE FUNCTION expense_prep_task_title();

-- Retry-safe task creation: a repeated Idempotency-Key returns the first task.
ALTER TABLE prep_tasks
    ADD COLUMN idempotency_key TEXT CHECK (octet_length(idempotency_key) BETWEEN 1 AND 128),
    ADD COLUMN request_hash BYTEA CHECK (octet_length(request_hash) = 32),
    ADD CONSTRAINT prep_tasks_request_pair CHECK ((idempotency_key IS NULL) = (request_hash IS NULL));
CREATE UNIQUE INDEX prep_tasks_idempotency_idx ON prep_tasks (trip_id, created_by_user_id, idempotency_key) WHERE idempotency_key IS NOT NULL;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM expenses WHERE prep_task_id IS NOT NULL OR prep_task_name <> '') THEN
        RAISE EXCEPTION 'Expenses are linked to prep tasks; preserve the links before downgrading';
    END IF;
END $$;
-- +goose StatementEnd
DROP INDEX prep_tasks_idempotency_idx;
ALTER TABLE prep_tasks DROP CONSTRAINT prep_tasks_request_pair, DROP COLUMN request_hash, DROP COLUMN idempotency_key;
DROP TRIGGER expense_prep_task_title ON prep_tasks;
DROP FUNCTION expense_prep_task_title();
DROP INDEX expenses_prep_task_id_idx;
ALTER TABLE expenses DROP COLUMN prep_task_name, DROP COLUMN prep_task_id;
