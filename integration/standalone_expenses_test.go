package integration

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"travel-planner/travel-planner-api/internal/expenses"
	"travel-planner/travel-planner-api/internal/itinerary"
	"travel-planner/travel-planner-api/internal/memberships"
)

// standaloneExpenseScenario covers costs with no activity or task: who may add
// them, paying one, putting one on an activity later, and estimates made before
// everyone has joined.
func standaloneExpenseScenario(t *testing.T, ctx context.Context, pool *pgxpool.Pool, source int64, users []int64, request func(int64, string, string, any, string, int, any)) {
	t.Helper()
	owner, member, viewer := users[0], users[2], users[3]
	var trip int64
	if err := pool.QueryRow(ctx, `INSERT INTO trips (owner_user_id,name,destination,start_date,end_date,time_zone,destination_place_id)
		SELECT owner_user_id,'Standalone costs',destination,start_date,end_date,time_zone,destination_place_id FROM trips WHERE id=$1 RETURNING id`, source).Scan(&trip); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO trip_members (trip_id,user_id,role) VALUES ($1,$2,'member'),($1,$3,'viewer')`, trip, member, viewer); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("/api/v1/trips/%d", trip)
	var tour itinerary.Activity
	request(owner, "POST", base+"/activities", map[string]any{"title": "Island tour", "starts_at": "2026-10-02T01:00:00Z", "ends_at": "2026-10-02T03:00:00Z", "time_zone": "Asia/Manila"}, "", 201, &tour)

	van := expenses.ExpenseInput{Description: "Van", Currency: "PHP", Amount: "9000", Date: "2026-10-01", SplitMode: "equal", Shares: []expenses.Share{{UserID: owner}, {UserID: member}}}
	request(member, "POST", base+"/expenses", van, "standalone-member", 403, nil)
	request(viewer, "POST", base+"/expenses", van, "standalone-viewer", 403, nil)
	var saved expenses.Record
	request(owner, "POST", base+"/expenses", van, "standalone-van", 201, &saved)
	if saved.ActivityID != 0 || saved.ActivityName != "" || saved.PayerID != 0 || saved.Estimate {
		t.Fatalf("standalone cost: %+v", saved)
	}
	request(owner, "POST", base+"/expense_payments", expenses.TransactionInput{ExpenseID: saved.ID, PayerID: owner, Currency: "PHP", Amount: "1000", Date: "2026-10-01"}, "standalone-deposit", 201, nil)
	van.ActivityID, van.Version = tour.ID, saved.Version
	vanPath := fmt.Sprintf("%s/expenses/%d", base, saved.ID)
	request(member, "PUT", vanPath, van, "", 403, nil)
	request(owner, "PUT", vanPath, van, "", 200, &saved)
	if saved.ActivityID != tour.ID || saved.ActivityName != "Island tour" {
		t.Fatalf("cost was not put on the activity: %+v", saved)
	}
	// A replacement that forgets the activity must not silently detach it.
	van.ActivityID, van.Version = 0, saved.Version
	request(owner, "PUT", vanPath, van, "", 400, nil)

	estimate := expenses.ExpenseInput{Estimate: true, Description: "Rooms", Currency: "PHP", Amount: "6000", Date: "2026-10-01", SplitMode: "equal", Shares: []expenses.Share{{UserID: owner}}}
	for name, change := range map[string]func(*expenses.ExpenseInput){
		"payer":   func(in *expenses.ExpenseInput) { in.PayerID = owner },
		"coverer": func(in *expenses.ExpenseInput) { in.PlannedCovererID, in.PlannedCoverAmount = owner, "100" },
		"exact": func(in *expenses.ExpenseInput) {
			in.SplitMode, in.Shares = "exact", []expenses.Share{{UserID: owner, Amount: "6000"}}
		},
	} {
		bad := estimate
		change(&bad)
		request(owner, "POST", base+"/expenses", bad, "estimate-"+name, 400, nil)
	}
	split := func(step string, estimated bool, want ...expenses.Share) {
		t.Helper()
		// Decode into a fresh record: false fields are left out of the response.
		id := saved.ID
		saved = expenses.Record{}
		request(owner, "GET", fmt.Sprintf("%s/expenses/%d", base, id), nil, "", 200, &saved)
		if saved.Estimate != estimated || !reflect.DeepEqual(saved.Shares, want) {
			t.Fatalf("%s: estimate=%v shares=%+v, want %v %+v", step, saved.Estimate, saved.Shares, estimated, want)
		}
	}
	saved = expenses.Record{}
	request(owner, "POST", base+"/expenses", estimate, "estimate-rooms", 201, &saved)
	request(owner, "POST", base+"/expenses", estimate, "estimate-rooms", 200, nil)
	// Sent for the owner alone, it is shared with the member already on the trip.
	split("created", true, expenses.Share{UserID: owner, Amount: "3000"}, expenses.Share{UserID: member, Amount: "3000"})

	path := fmt.Sprintf("%s/expenses/%d", base, saved.ID)
	link := estimate
	link.Estimate, link.ActivityID, link.Version = false, tour.ID, saved.Version
	link.Shares = []expenses.Share{{UserID: owner}, {UserID: member}}
	request(owner, "PUT", path, link, "", 200, nil)
	split("linked", true, expenses.Share{UserID: owner, Amount: "3000"}, expenses.Share{UserID: member, Amount: "3000"})
	if saved.ActivityID != tour.ID {
		t.Fatalf("estimate was not linked: %+v", saved)
	}
	marked := link
	marked.Estimate, marked.Version = true, saved.Version
	request(owner, "PUT", path, marked, "", 400, nil)

	request(owner, "PUT", fmt.Sprintf("%s/members/%d", base, viewer), memberships.RoleInput{Role: memberships.RoleMember}, "", 200, nil)
	third := []expenses.Share{{UserID: owner, Amount: "2000"}, {UserID: member, Amount: "2000"}, {UserID: viewer, Amount: "2000"}}
	split("joined after linking", true, third...)

	link.Amount, link.Version = "9000", saved.Version
	request(owner, "PUT", path, link, "", 200, nil)
	split("edited", false, expenses.Share{UserID: owner, Amount: "4500"}, expenses.Share{UserID: member, Amount: "4500"})

	planned := map[string]any{"title": "Dinner", "starts_at": "2026-10-02T04:00:00Z", "ends_at": "2026-10-02T05:00:00Z", "time_zone": "Asia/Manila", "expense_changes": []expenses.CostChange{{ExpenseInput: estimate}}}
	request(owner, "POST", base+"/activities", planned, "plan-estimate", 400, nil)
}
