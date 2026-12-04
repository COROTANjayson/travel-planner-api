package expenses

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

// Personal expenses are private to their creator. They are deliberately not a
// ledger kind: no shared query, total, balance, or history reads this table.
type PersonalInput struct {
	ActivityID  int64  `json:"activity_id,omitempty"`
	Description string `json:"description"`
	Currency    string `json:"currency"`
	Amount      string `json:"amount_minor"`
	Date        string `json:"incurred_on"`
	Version     int64  `json:"version,omitempty"`
}

type PersonalRecord struct {
	ID               int64     `json:"id"`
	TripID           int64     `json:"trip_id"`
	CreatorID        int64     `json:"created_by_user_id"`
	ActivityID       int64     `json:"activity_id,omitempty"`
	ActivityName     string    `json:"activity_name,omitempty"`
	ActivityCategory string    `json:"activity_category,omitempty"`
	Description      string    `json:"description"`
	Currency         string    `json:"currency"`
	Amount           string    `json:"amount_minor"`
	Date             string    `json:"incurred_on"`
	Version          int64     `json:"version"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

func validatePersonal(in PersonalInput) (PersonalInput, error) {
	if !supported(in.Currency) {
		return in, invalid("unsupported currency")
	}
	if _, err := minor(in.Amount, false); err != nil {
		return in, err
	}
	if err := validDate(in.Date); err != nil {
		return in, err
	}
	in.Description = strings.TrimSpace(in.Description)
	if in.Description == "" || utf8.RuneCountInString(in.Description) > 200 {
		return in, invalid("expense name is required and can be up to 200 characters")
	}
	if in.ActivityID < 0 {
		return in, invalid("activity must belong to this trip")
	}
	return in, nil
}

func (s *Service) listPersonal(ctx context.Context, actor, trip int64, currency string, limit, offset int) ([]PersonalRecord, error) {
	if err := s.authz.RequireParticipant(ctx, actor, trip); err != nil {
		return nil, err
	}
	if currency != "" && !supported(currency) {
		return nil, invalid("unsupported currency")
	}
	return s.store.ListPersonal(ctx, actor, trip, currency, limit, offset)
}

func (s *Service) getPersonal(ctx context.Context, actor, trip, id int64) (PersonalRecord, error) {
	if err := s.authz.RequireParticipant(ctx, actor, trip); err != nil {
		return PersonalRecord{}, err
	}
	return s.store.GetPersonal(ctx, actor, trip, id)
}

func (s *Service) savePersonal(ctx context.Context, actor, trip, id int64, in PersonalInput, key string) (PersonalRecord, bool, error) {
	if err := s.authz.RequireParticipant(ctx, actor, trip); err != nil {
		return PersonalRecord{}, false, err
	}
	if err := validSubmission(id, in.Version, key); err != nil {
		return PersonalRecord{}, false, err
	}
	in, err := validatePersonal(in)
	if err != nil {
		return PersonalRecord{}, false, err
	}
	canonical, _ := json.Marshal(in)
	hash := sha256.Sum256(canonical)
	return s.store.SavePersonal(ctx, actor, trip, id, in, key, hash[:])
}

func (s *Service) removePersonal(ctx context.Context, actor, trip, id, version int64) error {
	if err := s.authz.RequireParticipant(ctx, actor, trip); err != nil {
		return err
	}
	if version < 1 {
		return invalid("positive version is required")
	}
	return s.store.DeletePersonal(ctx, actor, trip, id, version)
}
