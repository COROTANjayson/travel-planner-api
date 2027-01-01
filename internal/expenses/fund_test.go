package expenses

import (
	"reflect"
	"testing"
)

func TestFundUses(t *testing.T) {
	money := []FundContribution{
		{ID: 1, MemberID: 2, Amount: "1000", Used: "300", Returned: "200"},                    // 500 left, any expense
		{ID: 2, MemberID: 2, Amount: "400", Used: "0", Returned: "0", ExpenseIDs: []int64{9}}, // another expense only
		{ID: 3, MemberID: 2, Amount: "900", Used: "0", Returned: "0", ExpenseIDs: []int64{7}}, // this expense
		{ID: 4, MemberID: 3, Amount: "250", Used: "0", Returned: "0"},
	}
	uses, shares := fundUses(money, 7, 1, []Share{{1, "1100"}, {2, "1100"}, {3, "1100"}, {4, "1100"}})
	if want := []fundUse{{1, 2, 500}, {3, 2, 600}, {4, 3, 250}}; !reflect.DeepEqual(uses, want) {
		t.Fatalf("uses %v want %v", uses, want)
	}
	if want := []FundShare{{2, "1100", "0"}, {3, "250", "850"}, {4, "0", "1100"}}; !reflect.DeepEqual(shares, want) {
		t.Fatalf("shares %v want %v", shares, want)
	}
}
