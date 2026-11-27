-- +goose Up
-- Private spending already paid by its creator. Never part of the shared ledger.
CREATE TABLE personal_expenses (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    trip_id BIGINT NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
    created_by_user_id BIGINT NOT NULL REFERENCES users(id),
    activity_id BIGINT REFERENCES itinerary_items(id) ON DELETE SET NULL,
    activity_name TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL CHECK (length(trim(description)) > 0 AND octet_length(description) <= 200),
    currency TEXT NOT NULL CHECK (currency IN ('PHP','USD','EUR','GBP','JPY','SGD','THB','VND','IDR','MYR','AUD','CAD','CNY','HKD','KRW','TWD','CHF')),
    amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
    incurred_on DATE NOT NULL CHECK (incurred_on BETWEEN DATE '0001-01-01' AND DATE '9999-12-31'),
    version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0),
    idempotency_key TEXT NOT NULL CHECK (octet_length(idempotency_key) BETWEEN 1 AND 128),
    request_hash BYTEA NOT NULL CHECK (octet_length(request_hash) = 32),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ,
    UNIQUE (trip_id, created_by_user_id, idempotency_key)
);
CREATE INDEX personal_expenses_owner_date_idx ON personal_expenses (trip_id, created_by_user_id, incurred_on DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX personal_expenses_activity_idx ON personal_expenses (activity_id) WHERE activity_id IS NOT NULL;

-- Keep the last activity title after a rename and later deletion, as shared costs do.
-- +goose StatementBegin
CREATE FUNCTION personal_expense_activity_title() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE personal_expenses SET activity_name=NEW.title WHERE activity_id=NEW.id;
 RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER personal_expense_activity_title AFTER UPDATE OF title ON itinerary_items FOR EACH ROW EXECUTE FUNCTION personal_expense_activity_title();

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM personal_expenses) THEN
  RAISE EXCEPTION 'Personal expenses exist; preserve them before downgrading';
 END IF;
END $$;
-- +goose StatementEnd
DROP TRIGGER personal_expense_activity_title ON itinerary_items;
DROP FUNCTION personal_expense_activity_title();
DROP TABLE personal_expenses;
