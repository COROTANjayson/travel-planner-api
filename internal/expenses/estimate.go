package expenses

import (
	"context"
	"crypto/sha256"
	"math"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// Marks the idempotency key of a cost copied from a template; recordSQL reads it
// back as Record.FromTemplate.
const templateKeyPrefix = "template-estimate:"

// Estimate is a template cost copied into a new trip. Amount is the group
// total, or for the per_person basis what one person pays.
type Estimate struct {
	Description, Currency, Amount, Basis, Date string
	ActivityID, PrepTaskID                     int64
}

// AddEstimates records costs with no payer, marked as estimates, inside the
// caller's transaction, then shares them across the trip's current travelers.
func AddEstimates(ctx context.Context, tx pgx.Tx, actor, trip int64, list []Estimate) error {
	for i, e := range list {
		in, err := validate(writeInput{ExpenseInput: ExpenseInput{
			ActivityID: e.ActivityID, PrepTaskID: e.PrepTaskID, AmountBasis: e.Basis,
			Description: e.Description, Currency: e.Currency, Amount: e.Amount, Date: e.Date,
			SplitMode: "equal", Shares: []Share{{UserID: actor}},
		}}, expense)
		if err != nil {
			return err
		}
		key := templateKeyPrefix + strconv.Itoa(i)
		hash := sha256.Sum256([]byte(key))
		saved, _, err := saveTx(ctx, tx, actor, trip, expense, 0, in, key, hash[:])
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE expenses SET estimate=true WHERE id=$1", saved.ID); err != nil {
			return err
		}
	}
	return ResplitEstimates(ctx, tx, trip)
}

// ResplitEstimates shares every estimate on the trip equally across its current
// travelers: the owner and every member who is not a viewer. Per-person
// estimates keep what each person pays, so their total follows the headcount.
// Call it inside the transaction that changed who is on the trip.
func ResplitEstimates(ctx context.Context, tx pgx.Tx, trip int64) error {
	rows, err := tx.Query(ctx, `SELECT owner_user_id FROM trips WHERE id=$1
		UNION SELECT user_id FROM trip_members WHERE trip_id=$1 AND role<>'viewer' ORDER BY 1`, trip)
	if err != nil {
		return err
	}
	people, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil || len(people) == 0 {
		return err
	}
	type cost struct {
		id                                         int64
		description, currency, amount, date, basis string
		shares                                     int64
	}
	rows, err = tx.Query(ctx, `SELECT e.id, e.description, e.currency, e.amount_minor::text, to_char(e.incurred_on,'YYYY-MM-DD'), e.amount_basis,
		(SELECT count(*) FROM expense_shares s WHERE s.expense_id=e.id)
		FROM expenses e WHERE e.trip_id=$1 AND e.estimate AND e.deleted_at IS NULL ORDER BY e.id FOR UPDATE`, trip)
	if err != nil {
		return err
	}
	costs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (cost, error) {
		var c cost
		return c, row.Scan(&c.id, &c.description, &c.currency, &c.amount, &c.date, &c.basis, &c.shares)
	})
	if err != nil {
		return err
	}
	for _, c := range costs {
		amount := c.amount
		if c.basis == "per_person" {
			total, err := strconv.ParseInt(c.amount, 10, 64)
			if err != nil {
				return err
			}
			each := total / max(c.shares, 1)
			if each > math.MaxInt64/int64(len(people)) {
				return invalid("estimate is too large for this many travelers")
			}
			amount = strconv.FormatInt(each*int64(len(people)), 10)
		}
		shares := make([]Share, len(people))
		for i, id := range people {
			shares[i] = Share{UserID: id}
		}
		in, err := validate(writeInput{ExpenseInput: ExpenseInput{
			Description: c.description, Currency: c.currency, Amount: amount, Date: c.date,
			AmountBasis: c.basis, SplitMode: "equal", Shares: shares,
		}}, expense)
		if err != nil {
			return err
		}
		// One round trip per cost: this runs on every change to who is on the trip.
		batch := &pgx.Batch{}
		batch.Queue("DELETE FROM expense_shares WHERE expense_id=$1", c.id)
		for _, s := range in.Shares {
			batch.Queue("INSERT INTO expense_shares (expense_id,user_id,amount_minor) VALUES ($1,$2,$3::text::bigint)", c.id, s.UserID, s.Amount)
		}
		batch.Queue("UPDATE expenses SET amount_minor=$2::text::bigint, version=version+1, updated_at=now() WHERE id=$1", c.id, in.Amount)
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
	}
	if len(costs) == 0 {
		return nil
	}
	// Per-person totals grew with the headcount: refuse the change rather than
	// leave a currency total that every later expense write would reject.
	_, err = summary(ctx, tx, trip)
	return err
}
