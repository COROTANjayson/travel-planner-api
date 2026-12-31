package expenses

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strconv"
)

// The trip fund is money members gave ahead, held by one owner or editor.
// It is not a shared pot: a member's money only ever pays that member's shares.

type FundInput struct {
	MemberID int64  `json:"member_user_id"`
	Amount   string `json:"amount_minor"`
	Date     string `json:"given_on"`
	// ExpenseIDs sets the money aside for these expenses; empty means any group expense.
	ExpenseIDs []int64 `json:"expense_ids"`
	Version    int64   `json:"version,omitempty"`
}

type FundReturnInput struct {
	MemberID int64  `json:"member_user_id"`
	Amount   string `json:"amount_minor"`
	Date     string `json:"returned_on"`
}

type FundContribution struct {
	ID       int64 `json:"id"`
	MemberID int64 `json:"member_user_id"`
	// HolderID is who recorded it, and so who held it.
	HolderID int64  `json:"holder_user_id"`
	Currency string `json:"currency"`
	Amount   string `json:"amount_minor"`
	Used     string `json:"used_minor"`
	Returned string `json:"returned_minor"`
	Date     string `json:"given_on"`
	// ExpenseIDs lists only expenses the member still shares, so an empty list
	// also covers money whose expenses were all deleted.
	ExpenseIDs []int64 `json:"expense_ids"`
	Version    int64   `json:"version"`
}

func (c FundContribution) left() int64 {
	return storedMinor(c.Amount) - storedMinor(c.Used) - storedMinor(c.Returned)
}

type Fund struct {
	// Currency is that of the money left, else the trip's: a new destination can
	// change the trip's currency while someone still holds money.
	Currency string `json:"currency"`
	// HolderID is 0 while nobody holds money, when any owner or editor may start.
	HolderID      int64              `json:"holder_user_id"`
	Contributions []FundContribution `json:"contributions"`
	People        []Person           `json:"people"`
}

func (f Fund) left() int64 {
	var total int64
	for _, c := range f.Contributions {
		total += c.left()
	}
	return total
}

// FundShare is what one member's share of a payment takes from their fund money,
// and what they then owe the holder.
type FundShare struct {
	UserID int64  `json:"user_id"`
	Used   string `json:"used_minor"`
	Owes   string `json:"owes_minor"`
}

type fundUse struct {
	contribution, member, amount int64
}

// fundUses covers each member's part of a payment from their own money, oldest
// first. What their money can't cover stays owed to the payer.
func fundUses(contributions []FundContribution, expenseID, payer int64, allocations []Share) ([]fundUse, []FundShare) {
	uses, shares := []fundUse{}, []FundShare{}
	for _, a := range allocations {
		if a.UserID == payer {
			continue
		}
		owed := storedMinor(a.Amount)
		var used int64
		for _, c := range contributions {
			if c.MemberID != a.UserID || (len(c.ExpenseIDs) > 0 && !slices.Contains(c.ExpenseIDs, expenseID)) {
				continue
			}
			if n := min(owed, c.left()); n > 0 {
				uses = append(uses, fundUse{c.ID, a.UserID, n})
				owed -= n
				used += n
			}
		}
		shares = append(shares, FundShare{a.UserID, minorText(used), minorText(owed)})
	}
	return uses, shares
}

func fundKey(payment int64, use fundUse) string {
	return "fund:" + strconv.FormatInt(payment, 10) + ":" + strconv.FormatInt(use.contribution, 10)
}

func (s *Service) fund(ctx context.Context, actor, trip int64) (Fund, error) {
	if err := s.authz.RequireParticipant(ctx, actor, trip); err != nil {
		return Fund{}, err
	}
	return s.store.Fund(ctx, trip)
}

func (s *Service) saveFundMoney(ctx context.Context, actor, trip, id int64, in FundInput, key string) (Fund, bool, error) {
	if err := s.authz.RequireParticipant(ctx, actor, trip); err != nil {
		return Fund{}, false, err
	}
	if err := validSubmission(id, in.Version, key); err != nil {
		return Fund{}, false, err
	}
	if _, err := minor(in.Amount, false); err != nil {
		return Fund{}, false, err
	}
	if err := validDate(in.Date); err != nil {
		return Fund{}, false, err
	}
	if in.MemberID <= 0 {
		return Fund{}, false, invalid("choose who gave the money")
	}
	if len(in.ExpenseIDs) > 1000 {
		return Fund{}, false, invalid("choose up to 1000 expenses")
	}
	in.ExpenseIDs = append([]int64{}, in.ExpenseIDs...)
	slices.Sort(in.ExpenseIDs)
	in.ExpenseIDs = slices.Compact(in.ExpenseIDs)
	canonical, _ := json.Marshal(in)
	hash := sha256.Sum256(canonical)
	return s.store.SaveFundMoney(ctx, actor, trip, id, in, key, hash[:])
}

func (s *Service) removeFundMoney(ctx context.Context, actor, trip, id, version int64) error {
	if err := s.authz.RequireParticipant(ctx, actor, trip); err != nil {
		return err
	}
	if version < 1 {
		return invalid("positive version is required")
	}
	return s.store.DeleteFundMoney(ctx, actor, trip, id, version)
}

func (s *Service) returnFundMoney(ctx context.Context, actor, trip int64, in FundReturnInput, key string) (Fund, error) {
	if err := s.authz.RequireParticipant(ctx, actor, trip); err != nil {
		return Fund{}, err
	}
	if err := validSubmission(0, 0, key); err != nil {
		return Fund{}, err
	}
	if _, err := minor(in.Amount, false); err != nil {
		return Fund{}, err
	}
	if err := validDate(in.Date); err != nil {
		return Fund{}, err
	}
	canonical, _ := json.Marshal(in)
	hash := sha256.Sum256(canonical)
	return s.store.ReturnFundMoney(ctx, actor, trip, in, key, hash[:])
}
