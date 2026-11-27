package expenses

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"travel-planner/travel-planner-api/internal/apperror"
)

type removalTx struct {
	pgx.Tx
	hasPayments bool
	err         error
}

func (tx removalTx) QueryRow(context.Context, string, ...any) pgx.Row { return tx }
func (tx removalTx) Scan(dest ...any) error {
	*dest[0].(*bool) = tx.hasPayments
	return tx.err
}

func TestCoveredExpenseRemovalPermissions(t *testing.T) {
	old := Record{ID: 10, CreatorID: 1, PayerID: 1, ActivityName: "Tour"}
	lookupError := errors.New("payment lookup failed")
	for _, tc := range []struct {
		name string
		role string
		tx   removalTx
		want error
	}{
		{"member with payments", "member", removalTx{hasPayments: true}, apperror.ErrForbidden},
		{"member without payments", "member", removalTx{}, nil},
		{"owner with payments", "owner", removalTx{hasPayments: true}, nil},
		{"editor with payments", "editor", removalTx{hasPayments: true}, nil},
		{"lookup failure", "member", removalTx{err: lookupError}, lookupError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateRemoval(context.Background(), tc.tx, 1, 2, expense, old, map[int64]string{1: tc.role})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
