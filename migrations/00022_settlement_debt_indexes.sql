-- +goose Up
-- Repayment checks look settlements up by debt across all trips, and deleting a
-- payment or loan checks these foreign keys; both scanned the whole table.
CREATE INDEX settlements_payment_id_idx ON settlements (payment_id) WHERE payment_id IS NOT NULL;
CREATE INDEX settlements_loan_id_idx ON settlements (loan_id) WHERE loan_id IS NOT NULL;

-- +goose Down
DROP INDEX settlements_loan_id_idx;
DROP INDEX settlements_payment_id_idx;
