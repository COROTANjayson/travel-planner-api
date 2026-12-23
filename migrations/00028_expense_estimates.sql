-- +goose Up
-- Costs copied from a template. While estimate is true the cost has no payments
-- and is shared equally by everyone on the trip, re-split as people join or
-- leave; editing it or recording a payment clears the mark.
ALTER TABLE expenses ADD COLUMN estimate BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
-- Estimates stay as ordinary costs; they only stop re-splitting.
ALTER TABLE expenses DROP COLUMN estimate;
