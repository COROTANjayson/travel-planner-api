-- +goose Up
-- Money members give ahead to one owner or editor, who pays vendors from it.
ALTER TABLE trips ADD COLUMN fund_holder_user_id BIGINT REFERENCES users(id);
CREATE TABLE fund_contributions (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    trip_id BIGINT NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
    created_by_user_id BIGINT NOT NULL REFERENCES users(id),
    member_user_id BIGINT NOT NULL REFERENCES users(id),
    currency TEXT NOT NULL,
    amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
    given_on DATE NOT NULL,
    version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0),
    idempotency_key TEXT NOT NULL CHECK (octet_length(idempotency_key) BETWEEN 1 AND 128),
    request_hash BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ,
    UNIQUE (trip_id, created_by_user_id, idempotency_key)
);
CREATE INDEX fund_contributions_trip ON fund_contributions (trip_id, member_user_id) WHERE deleted_at IS NULL;
-- What the money is set aside for. No live expense left means any group expense.
CREATE TABLE fund_contribution_expenses (
    contribution_id BIGINT NOT NULL REFERENCES fund_contributions(id) ON DELETE CASCADE,
    expense_id BIGINT NOT NULL REFERENCES expenses(id) ON DELETE CASCADE,
    PRIMARY KEY (contribution_id, expense_id)
);
CREATE INDEX fund_contribution_expenses_expense ON fund_contribution_expenses (expense_id);
-- One request can return parts of several contributions, one row each.
CREATE TABLE fund_returns (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    trip_id BIGINT NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
    contribution_id BIGINT NOT NULL REFERENCES fund_contributions(id) ON DELETE CASCADE,
    created_by_user_id BIGINT NOT NULL REFERENCES users(id),
    amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
    returned_on DATE NOT NULL,
    idempotency_key TEXT NOT NULL CHECK (octet_length(idempotency_key) BETWEEN 1 AND 128),
    request_hash BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (contribution_id, created_by_user_id, idempotency_key)
);
CREATE INDEX fund_returns_trip ON fund_returns (trip_id);
-- Money used from the fund is a repayment to the holder, taken from one contribution.
ALTER TABLE settlements ADD COLUMN fund_contribution_id BIGINT REFERENCES fund_contributions(id);
ALTER TABLE settlements ADD CONSTRAINT settlement_fund_payment CHECK (fund_contribution_id IS NULL OR payment_id IS NOT NULL);
CREATE INDEX settlements_fund ON settlements (fund_contribution_id) WHERE fund_contribution_id IS NOT NULL;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM fund_contributions) THEN
  RAISE EXCEPTION 'Trip fund money exists; preserve it before downgrading';
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE settlements DROP CONSTRAINT settlement_fund_payment, DROP COLUMN fund_contribution_id;
DROP TABLE fund_returns;
DROP TABLE fund_contribution_expenses;
DROP TABLE fund_contributions;
ALTER TABLE trips DROP COLUMN fund_holder_user_id;
