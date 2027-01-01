package expenses

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"travel-planner/travel-planner-api/internal/apperror"
)

// readFund lists live contributions, oldest first: the order money is used and returned in.
func readFund(ctx context.Context, q querier, trip int64) (Fund, error) {
	fund := Fund{Contributions: []FundContribution{}, People: []Person{}}
	if err := q.QueryRow(ctx, `SELECT currency,COALESCE(fund_holder_user_id,0) FROM trips WHERE id=$1`, trip).Scan(&fund.Currency, &fund.HolderID); errors.Is(err, pgx.ErrNoRows) {
		return fund, apperror.ErrNotFound
	} else if err != nil {
		return fund, err
	}
	rows, err := q.Query(ctx, `SELECT c.id,c.member_user_id,c.created_by_user_id,c.currency,c.amount_minor::text,to_char(c.given_on,'YYYY-MM-DD'),c.version,
		(SELECT COALESCE(sum(s.amount_minor),0)::text FROM settlements s WHERE s.fund_contribution_id=c.id AND s.deleted_at IS NULL),
		(SELECT COALESCE(sum(r.amount_minor),0)::text FROM fund_returns r WHERE r.contribution_id=c.id),
		ARRAY(SELECT l.expense_id FROM fund_contribution_expenses l JOIN expenses e ON e.id=l.expense_id AND e.deleted_at IS NULL AND e.currency=c.currency
			JOIN expense_shares s ON s.expense_id=e.id AND s.user_id=c.member_user_id WHERE l.contribution_id=c.id ORDER BY l.expense_id)
		FROM fund_contributions c WHERE c.trip_id=$1 AND c.deleted_at IS NULL ORDER BY c.given_on,c.id`, trip)
	if err != nil {
		return fund, err
	}
	for rows.Next() {
		var c FundContribution
		if err := rows.Scan(&c.ID, &c.MemberID, &c.HolderID, &c.Currency, &c.Amount, &c.Date, &c.Version, &c.Used, &c.Returned, &c.ExpenseIDs); err != nil {
			rows.Close()
			return fund, err
		}
		if c.left() > 0 {
			fund.Currency = c.Currency
		}
		fund.Contributions = append(fund.Contributions, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fund, err
	}
	if fund.left() == 0 {
		fund.HolderID = 0
	}
	fund.People, err = historicalPeople(ctx, q, trip)
	return fund, err
}

func (r *Repository) Fund(ctx context.Context, trip int64) (Fund, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Fund{}, err
	}
	defer tx.Rollback(ctx)
	fund, err := readFund(ctx, tx, trip)
	if err != nil {
		return fund, err
	}
	return fund, tx.Commit(ctx)
}

// lockFund locks the trip and checks the actor may change the fund: its holder,
// or any owner or editor while nobody holds money.
func lockFund(ctx context.Context, tx pgx.Tx, actor, trip int64) (Fund, map[int64]string, error) {
	roles, err := lockWriter(ctx, tx, actor, trip)
	if err != nil {
		return Fund{}, nil, err
	}
	if !editor(roles[actor]) {
		return Fund{}, nil, apperror.ErrForbidden
	}
	fund, err := readFund(ctx, tx, trip)
	if err != nil {
		return Fund{}, nil, err
	}
	if fund.HolderID != 0 && fund.HolderID != actor {
		return Fund{}, nil, conflict("someone else holds the trip fund money")
	}
	return fund, roles, nil
}

func contribution(fund Fund, id int64) (FundContribution, error) {
	for _, c := range fund.Contributions {
		if c.ID == id {
			return c, nil
		}
	}
	return FundContribution{}, apperror.ErrNotFound
}

func (r *Repository) SaveFundMoney(ctx context.Context, actor, trip, id int64, in FundInput, key string, hash []byte) (Fund, bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Fund{}, false, err
	}
	defer tx.Rollback(ctx)
	fund, roles, err := lockFund(ctx, tx, actor, trip)
	if err != nil {
		return Fund{}, false, err
	}
	created := id == 0
	if created {
		var originalHash []byte
		var deleted *time.Time
		err := tx.QueryRow(ctx, `SELECT request_hash,deleted_at FROM fund_contributions WHERE trip_id=$1 AND created_by_user_id=$2 AND idempotency_key=$3`, trip, actor, key).Scan(&originalHash, &deleted)
		if err == nil {
			if !bytes.Equal(hash, originalHash) || deleted != nil {
				return Fund{}, false, conflict("this submission key was already used; refresh before adding money again")
			}
			return fund, false, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return Fund{}, false, err
		}
	} else {
		old, err := contribution(fund, id)
		if err != nil {
			return Fund{}, false, err
		}
		if old.Version != in.Version {
			return Fund{}, false, conflict("this money changed; reload it before saving")
		}
		if old.Currency != fund.Currency {
			return Fund{}, false, conflict("this money was in another currency, so it can't change now")
		}
		spent := storedMinor(old.Used) + storedMinor(old.Returned)
		if storedMinor(in.Amount) < spent {
			return Fund{}, false, invalid("the amount can't be less than what was already used or returned")
		}
		if spent > 0 && in.MemberID != old.MemberID {
			return Fund{}, false, invalid("this money was already used or returned, so who gave it can't change")
		}
	}
	if in.MemberID == actor {
		return Fund{}, false, invalid("the person holding the trip fund can't give money to it")
	}
	if roles[in.MemberID] == "" {
		return Fund{}, false, invalid("whoever gave the money must be on this trip")
	}
	var matched int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM expenses e JOIN expense_shares s ON s.expense_id=e.id AND s.user_id=$3 WHERE e.trip_id=$1 AND e.id=ANY($2) AND e.deleted_at IS NULL AND e.currency=$4`, trip, in.ExpenseIDs, in.MemberID, fund.Currency).Scan(&matched); err != nil {
		return Fund{}, false, err
	}
	if matched != len(in.ExpenseIDs) {
		return Fund{}, false, invalid("choose expenses this member shares, in the trip fund's currency")
	}
	total, err := checkedAdd(fund.left(), storedMinor(in.Amount))
	if err != nil || total < 0 {
		return Fund{}, false, invalid("trip fund total exceeds the supported range")
	}
	if created {
		err = tx.QueryRow(ctx, `INSERT INTO fund_contributions(trip_id,created_by_user_id,member_user_id,currency,amount_minor,given_on,idempotency_key,request_hash) VALUES($1,$2,$3,$4,$5::text::bigint,$6::text::date,$7,$8) RETURNING id`, trip, actor, in.MemberID, fund.Currency, in.Amount, in.Date, key, hash).Scan(&id)
	} else {
		_, err = tx.Exec(ctx, `UPDATE fund_contributions SET member_user_id=$2,amount_minor=$3::text::bigint,given_on=$4::text::date,version=version+1,updated_at=now() WHERE id=$1`, id, in.MemberID, in.Amount, in.Date)
	}
	if err != nil {
		return Fund{}, false, err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM fund_contribution_expenses WHERE contribution_id=$1`, id); err != nil {
		return Fund{}, false, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO fund_contribution_expenses(contribution_id,expense_id) SELECT $1,unnest($2::bigint[])`, id, in.ExpenseIDs); err != nil {
		return Fund{}, false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE trips SET fund_holder_user_id=$2 WHERE id=$1`, trip, actor); err != nil {
		return Fund{}, false, err
	}
	fund, err = readFund(ctx, tx, trip)
	if err != nil {
		return Fund{}, false, err
	}
	return fund, created, tx.Commit(ctx)
}

func (r *Repository) DeleteFundMoney(ctx context.Context, actor, trip, id, version int64) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	fund, _, err := lockFund(ctx, tx, actor, trip)
	if err != nil {
		return err
	}
	old, err := contribution(fund, id)
	if err != nil {
		return err
	}
	if old.Version != version {
		return conflict("this money changed; reload before deleting")
	}
	if storedMinor(old.Used) > 0 || storedMinor(old.Returned) > 0 {
		return conflict("this money was already used or returned")
	}
	if _, err := tx.Exec(ctx, `UPDATE fund_contributions SET deleted_at=now(),updated_at=now(),version=version+1 WHERE id=$1`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) ReturnFundMoney(ctx context.Context, actor, trip int64, in FundReturnInput, key string, hash []byte) (Fund, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Fund{}, err
	}
	defer tx.Rollback(ctx)
	fund, _, err := lockFund(ctx, tx, actor, trip)
	if err != nil {
		return Fund{}, err
	}
	var originalHash []byte
	err = tx.QueryRow(ctx, `SELECT request_hash FROM fund_returns WHERE trip_id=$1 AND created_by_user_id=$2 AND idempotency_key=$3 LIMIT 1`, trip, actor, key).Scan(&originalHash)
	if err == nil {
		if !bytes.Equal(hash, originalHash) {
			return Fund{}, conflict("this submission key was already used; refresh before returning money again")
		}
		return fund, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Fund{}, err
	}
	amount := storedMinor(in.Amount)
	for _, c := range fund.Contributions {
		if c.MemberID != in.MemberID {
			continue
		}
		n := min(amount, c.left())
		if n == 0 {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO fund_returns(trip_id,contribution_id,created_by_user_id,amount_minor,returned_on,idempotency_key,request_hash) VALUES($1,$2,$3,$4,$5::text::date,$6,$7)`, trip, c.ID, actor, n, in.Date, key, hash); err != nil {
			return Fund{}, err
		}
		// An edit opened before this return must reload.
		if _, err := tx.Exec(ctx, `UPDATE fund_contributions SET version=version+1,updated_at=now() WHERE id=$1`, c.ID); err != nil {
			return Fund{}, err
		}
		amount -= n
	}
	if amount > 0 {
		return Fund{}, invalid("the amount is more than this member has left in the trip fund")
	}
	fund, err = readFund(ctx, tx, trip)
	if err != nil {
		return Fund{}, err
	}
	return fund, tx.Commit(ctx)
}

// fundForPayment checks that this payment may come from the trip fund.
func fundForPayment(ctx context.Context, tx pgx.Tx, actor, trip int64, in writeInput) (Fund, error) {
	fund, err := readFund(ctx, tx, trip)
	if err != nil {
		return fund, err
	}
	if fund.HolderID == 0 {
		return fund, conflict("the trip fund has no money left")
	}
	if fund.HolderID != actor || in.PayerID != actor {
		return fund, conflict("only the person holding the trip fund can pay from it")
	}
	if in.Currency != fund.Currency {
		return fund, invalid("the trip fund only pays expenses in its own currency")
	}
	return fund, nil
}

// payFromFund repays the holder from the members' money, as receipts linked to the payment.
func payFromFund(ctx context.Context, tx pgx.Tx, actor, trip, payment int64, in writeInput, hash []byte) error {
	fund, err := fundForPayment(ctx, tx, actor, trip, in)
	if err != nil {
		return err
	}
	uses, _ := fundUses(fund.Contributions, in.ExpenseID, in.PayerID, in.Allocations)
	for _, use := range uses {
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO settlements(trip_id,created_by_user_id,from_user_id,to_user_id,currency,amount_minor,paid_on,idempotency_key,request_hash,payment_id,fund_contribution_id) VALUES($1,$2,$3,$4,$5,$6,$7::text::date,$8,$9,$10,$11) RETURNING id`, trip, actor, use.member, in.PayerID, in.Currency, use.amount, in.Date, fundKey(payment, use), hash, payment, use.contribution).Scan(&id); err != nil {
			return err
		}
		receipt, err := get(ctx, tx, trip, settlement, id)
		if err != nil {
			return err
		}
		if err := appendReceiptHistory(ctx, tx, actor, id, "received", "Paid from the trip fund", nil, &receipt); err != nil {
			return err
		}
	}
	return nil
}

// putBackFundMoney makes the receiver of a fund receipt the holder again before it
// is reversed. Nobody else may hold the fund then, and it stays in one currency.
func putBackFundMoney(ctx context.Context, tx pgx.Tx, trip int64, receipt Record) error {
	fund, err := readFund(ctx, tx, trip)
	if err != nil {
		return err
	}
	if fund.HolderID != 0 && (fund.HolderID != receipt.ToID || fund.Currency != receipt.Currency) {
		return conflict("the trip fund has new money in it, so an earlier payment from it can't be undone")
	}
	tag, err := tx.Exec(ctx, `UPDATE trips SET fund_holder_user_id=$2 WHERE id=$1 AND (owner_user_id=$2 OR EXISTS(SELECT 1 FROM trip_members WHERE trip_id=$1 AND user_id=$2 AND role='editor'))`, trip, receipt.ToID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return conflict("whoever paid this from the trip fund no longer manages this trip, so it can't be undone")
	}
	return nil
}

// CheckFundMember refuses to take a person off the trip, or off managing it,
// while trip fund money depends on them. The caller holds the trip lock.
func CheckFundMember(ctx context.Context, tx pgx.Tx, trip, user int64, staysOn, managesTrip bool) error {
	fund, err := readFund(ctx, tx, trip)
	if err != nil {
		return err
	}
	blocked := fund.HolderID == user && !managesTrip
	for _, c := range fund.Contributions {
		blocked = blocked || (!staysOn && c.MemberID == user && c.left() > 0)
	}
	if blocked {
		return conflict("Return the trip fund money first")
	}
	return nil
}
