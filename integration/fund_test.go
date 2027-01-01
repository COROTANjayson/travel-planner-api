package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"travel-planner/travel-planner-api/internal/auth"
	"travel-planner/travel-planner-api/internal/database"
	"travel-planner/travel-planner-api/internal/expenses"
	"travel-planner/travel-planner-api/internal/itinerary"
	"travel-planner/travel-planner-api/internal/memberships"
	"travel-planner/travel-planner-api/internal/prep"
	"travel-planner/travel-planner-api/internal/server"
	"travel-planner/travel-planner-api/internal/trips"
)

func TestTripFund(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to a migrated _test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var databaseName string
	if err := pool.QueryRow(ctx, "SELECT current_database()").Scan(&databaseName); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(databaseName, "_test") {
		t.Fatal("integration database must end in _test")
	}
	users := make([]int64, 5)
	t.Cleanup(func() {
		cleanup, err := database.Open(context.Background(), url)
		if err != nil {
			t.Error(err)
			return
		}
		defer cleanup.Close()
		cleanupCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := cleanup.Exec(cleanupCtx, "DELETE FROM trips WHERE owner_user_id=ANY($1)", users); err != nil {
			t.Error(err)
		}
		if _, err := cleanup.Exec(cleanupCtx, "DELETE FROM users WHERE id=ANY($1)", users); err != nil {
			t.Error(err)
		}
	})
	stamp := time.Now().UnixNano()
	for i := range users {
		if err := pool.QueryRow(ctx, "INSERT INTO users (auth_subject,display_name) VALUES ($1,$2) RETURNING id", fmt.Sprintf("fund-test|%d|%d", stamp, i), fmt.Sprintf("Traveler %d", i)).Scan(&users[i]); err != nil {
			t.Fatal(err)
		}
	}
	owner, editor, member, viewer, outsider := users[0], users[1], users[2], users[3], users[4]
	place := destinationFixture(t, ctx, pool, url)
	newTrip := func(name string) int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO trips (owner_user_id,name,destination,start_date,end_date,time_zone,destination_place_id) VALUES ($1,$2,'Cebu','2026-10-01','2026-10-03','Asia/Manila',$3) RETURNING id`, owner, name, place).Scan(&id); err != nil {
			t.Fatal(err)
		}
		for i, role := range []string{"editor", "member", "viewer"} {
			if _, err := pool.Exec(ctx, "INSERT INTO trip_members (trip_id,user_id,role) VALUES ($1,$2,$3)", id, users[i+1], role); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	trip := newTrip("Fund test")
	authz := memberships.NewService(memberships.NewRepository(pool))
	identity := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.ParseInt(r.Header.Get("X-Test-User-ID"), 10, 64)
			if err != nil {
				w.WriteHeader(401)
				return
			}
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: id})))
		})
	}
	handler := server.Router(trips.NewService(trips.NewRepository(pool), authz), itinerary.NewService(itinerary.NewRepository(pool), authz), authz, expenses.NewService(expenses.NewRepository(pool), authz), prep.NewService(prep.NewRepository(pool), authz), identity, nil, nil, nil)
	perform := func(actor int64, method, path string, body any, key string) *httptest.ResponseRecorder {
		payload, err := json.Marshal(body)
		if err != nil {
			panic(err)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(payload)).WithContext(ctx)
		req.Header.Set("X-Test-User-ID", strconv.FormatInt(actor, 10))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	request := func(actor int64, method, path string, body any, key string, want int, target any) {
		t.Helper()
		w := perform(actor, method, path, body, key)
		if w.Code != want {
			t.Fatalf("%s %s status %d want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		if target != nil {
			if err := json.Unmarshal(w.Body.Bytes(), target); err != nil {
				t.Fatal(err)
			}
		}
	}
	base := fmt.Sprintf("/api/v1/trips/%d", trip)
	money := base + "/fund/contributions"
	read := func() expenses.Fund {
		t.Helper()
		var fund expenses.Fund
		request(viewer, "GET", base+"/fund", nil, "", 200, &fund)
		return fund
	}
	left := func(user int64) int64 {
		t.Helper()
		var total int64
		for _, c := range read().Contributions {
			if c.MemberID == user {
				given, _ := strconv.ParseInt(c.Amount, 10, 64)
				used, _ := strconv.ParseInt(c.Used, 10, 64)
				returned, _ := strconv.ParseInt(c.Returned, 10, 64)
				total += given - used - returned
			}
		}
		return total
	}
	addExpense := func(name, amount, currency string) expenses.Record {
		t.Helper()
		var record expenses.Record
		request(owner, "POST", base+"/expenses", map[string]any{"description": name, "currency": currency, "amount_minor": amount, "incurred_on": "2026-10-01", "split_mode": "equal", "shares": []map[string]any{{"user_id": owner}, {"user_id": editor}, {"user_id": member}, {"user_id": viewer}}}, "expense-"+name, 201, &record)
		return record
	}
	room, van, foreign := addExpense("Room", "4400", "PHP"), addExpense("Van", "4800", "PHP"), addExpense("Foreign", "400", "USD")
	give := func(who int64, amount string, ids ...int64) map[string]any {
		return map[string]any{"member_user_id": who, "amount_minor": amount, "given_on": "2026-09-20", "expense_ids": append([]int64{}, ids...)}
	}

	// Only an owner or editor starts it, never with their own money, and one person holds it.
	request(member, "POST", money, give(editor, "100"), "m", 403, nil)
	request(viewer, "POST", money, give(editor, "100"), "v", 403, nil)
	request(outsider, "GET", base+"/fund", nil, "", 404, nil)
	request(owner, "POST", money, give(owner, "100"), "own", 400, nil)
	request(owner, "POST", money, give(outsider, "100"), "out", 400, nil)
	request(owner, "POST", money, give(member, "100", foreign.ID), "foreign", 400, nil)
	request(owner, "POST", money, give(member, "1500", room.ID), "first", 201, nil)
	request(owner, "POST", money, give(member, "1500", room.ID), "first", 200, nil)
	request(owner, "POST", money, give(member, "1600", room.ID), "first", 409, nil)
	request(owner, "POST", money, give(viewer, "400"), "second", 201, nil)
	fund := read()
	if fund.HolderID != owner || fund.Currency != "PHP" || len(fund.Contributions) != 2 {
		t.Fatalf("fund %+v", fund)
	}
	request(editor, "POST", money, give(member, "100"), "rival", 409, nil)

	// Money left in the fund keeps its people on the trip.
	request(owner, "DELETE", fmt.Sprintf("%s/members/%d", base, member), nil, "", 409, nil)
	request(owner, "DELETE", fmt.Sprintf("%s/members/%d", base, viewer), nil, "", 409, nil)

	// Room is 1100 each: member is covered, viewer is 700 short, editor gave nothing.
	pay := map[string]any{"expense_id": room.ID, "currency": "PHP", "amount_minor": "4400", "paid_on": "2026-10-01", "payer_user_id": owner, "from_fund": true}
	preview := map[string]any{"currency": "PHP", "amount_minor": "4400", "paid_on": "2026-10-01", "payer_user_id": owner, "from_fund": true}
	var shown expenses.PaymentPreview
	request(owner, "POST", fmt.Sprintf("%s/expenses/%d/payment-preview", base, room.ID), preview, "", 200, &shown)
	want := map[int64][2]string{editor: {"0", "1100"}, member: {"1100", "0"}, viewer: {"400", "700"}}
	if len(shown.Fund) != 3 {
		t.Fatalf("preview %+v", shown.Fund)
	}
	for _, s := range shown.Fund {
		if want[s.UserID] != [2]string{s.Used, s.Owes} {
			t.Fatalf("preview share %+v want %v", s, want[s.UserID])
		}
	}
	for _, m := range shown.After.Members {
		if w, ok := want[m.UserID]; ok && m.Remaining != w[1] {
			t.Fatalf("preview leaves %+v want %v", m, w)
		}
	}
	if left(member) != 1500 {
		t.Fatal("a preview must not use money")
	}
	bad := func(change map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range pay {
			out[k] = v
		}
		for k, v := range change {
			out[k] = v
		}
		return out
	}
	request(editor, "POST", base+"/expense_payments", pay, "not-holder", 409, nil)
	request(owner, "POST", base+"/expense_payments", bad(map[string]any{"payer_user_id": editor}), "other-payer", 409, nil)
	request(owner, "POST", base+"/expense_payments", bad(map[string]any{"expense_id": foreign.ID, "currency": "USD", "amount_minor": "400"}), "usd", 400, nil)
	var payment, again expenses.Record
	request(owner, "POST", base+"/expense_payments", pay, "pay", 201, &payment)
	request(owner, "POST", base+"/expense_payments", pay, "pay", 200, &again)
	if again.ID != payment.ID || left(member) != 400 || left(viewer) != 0 {
		t.Fatalf("after payment: member %d viewer %d", left(member), left(viewer))
	}
	debtTo := func() map[int64]string {
		t.Helper()
		var l expenses.Ledger
		request(member, "GET", base+"/expense-ledger", nil, "", 200, &l)
		out := map[int64]string{}
		for _, d := range l.Debts {
			if d.PaymentID == payment.ID {
				out[d.FromID] = d.Amount
			}
		}
		return out
	}
	if d := debtTo(); d[editor] != "1100" || d[member] != "0" || d[viewer] != "700" {
		t.Fatalf("debts %v", d)
	}

	// Used money pins its contribution, and its receipts change only with the payment.
	first := read().Contributions[0]
	request(owner, "DELETE", fmt.Sprintf("%s/%d?version=%d", money, first.ID, first.Version), nil, "", 409, nil)
	low := give(member, "1000", room.ID)
	low["version"] = first.Version
	request(owner, "PUT", fmt.Sprintf("%s/%d", money, first.ID), low, "", 400, nil)
	var ledger expenses.Ledger
	request(owner, "GET", base+"/expense-ledger", nil, "", 200, &ledger)
	for _, s := range ledger.Settlements {
		if s.FundContributionID == 0 {
			t.Fatalf("receipt %+v is not marked as fund money", s)
		}
		request(owner, "DELETE", fmt.Sprintf("%s/settlements/%d?version=%d&correction_reason=no", base, s.ID, s.Version), nil, "", 409, nil)
	}

	// Undoing the payment puts the money back.
	request(owner, "DELETE", fmt.Sprintf("%s/expense_payments/%d?version=%d", base, payment.ID, payment.Version), nil, "", 204, nil)
	if left(member) != 1500 || left(viewer) != 400 {
		t.Fatalf("undo left member %d viewer %d", left(member), left(viewer))
	}

	// A repayment the payer received still has to be reversed by hand first.
	request(owner, "POST", base+"/expense_payments", pay, "pay-2", 201, &payment)
	request(owner, "POST", base+"/settlements", map[string]any{"payment_id": payment.ID, "currency": "PHP", "amount_minor": "700", "paid_on": "2026-10-02", "from_user_id": viewer, "to_user_id": owner}, "cash", 201, nil)
	request(owner, "DELETE", fmt.Sprintf("%s/expense_payments/%d?version=%d", base, payment.ID, payment.Version), nil, "", 409, nil)

	// Deleting the expense returns its money too, now for any group expense.
	request(owner, "DELETE", fmt.Sprintf("%s/expenses/%d?version=%d", base, room.ID, room.Version), nil, "", 204, nil)
	if c := read().Contributions[0]; left(member) != 1500 || len(c.ExpenseIDs) != 0 {
		t.Fatalf("after deletion %+v", c)
	}

	// Money for one expense is not used on another.
	first = read().Contributions[0]
	other := addExpense("Lunch", "400", "PHP")
	tied := give(member, "1500", other.ID)
	tied["version"] = first.Version
	request(owner, "PUT", fmt.Sprintf("%s/%d", money, first.ID), tied, "", 200, nil)
	pay["expense_id"], pay["amount_minor"] = van.ID, "4800"
	request(owner, "POST", base+"/expense_payments", pay, "van", 201, &payment)
	if left(member) != 1500 || left(viewer) != 0 {
		t.Fatalf("van used member %d viewer %d", left(member), left(viewer))
	}

	// Returns are capped, replay safely, and release everyone once nothing is left.
	back := map[string]any{"member_user_id": member, "amount_minor": "1501", "returned_on": "2026-10-03"}
	request(owner, "POST", base+"/fund/returns", back, "too-much", 400, nil)
	back["amount_minor"] = "1500"
	request(editor, "POST", base+"/fund/returns", back, "not-holder", 409, nil)
	request(owner, "POST", base+"/fund/returns", back, "back", 200, nil)
	request(owner, "POST", base+"/fund/returns", back, "back", 200, nil)
	if left(member) != 0 || read().HolderID != 0 {
		t.Fatalf("after return %+v", read())
	}
	request(owner, "DELETE", fmt.Sprintf("%s/members/%d", base, member), nil, "", 204, nil)

	// With nothing held, another editor can start again, and then can't be demoted.
	request(editor, "POST", money, give(viewer, "50"), "new-holder", 201, nil)
	if read().HolderID != editor {
		t.Fatal("the new holder should be the editor")
	}
	request(owner, "PUT", fmt.Sprintf("%s/members/%d", base, editor), map[string]any{"role": "viewer"}, "", 409, nil)

	// The owner's earlier payment can't put money back into the editor's fund.
	undoVan := fmt.Sprintf("%s/expense_payments/%d?version=%d", base, payment.ID, payment.Version)
	request(owner, "DELETE", undoVan, nil, "", 409, nil)

	// A new destination changes the trip's currency, not that of the money held.
	if _, err := pool.Exec(ctx, "UPDATE trips SET currency='JPY' WHERE id=$1", trip); err != nil {
		t.Fatal(err)
	}
	if read().Currency != "PHP" {
		t.Fatal("money held keeps its currency")
	}
	request(editor, "POST", base+"/fund/returns", map[string]any{"member_user_id": viewer, "amount_minor": "50", "returned_on": "2026-10-03"}, "back-2", 200, nil)
	if read().Currency != "JPY" {
		t.Fatal("an empty fund takes the trip's currency")
	}

	// Once nobody holds money, undoing it makes the owner the holder again.
	request(owner, "DELETE", undoVan, nil, "", 204, nil)
	if fund := read(); fund.HolderID != owner || fund.Currency != "PHP" || left(viewer) != 400 {
		t.Fatalf("after undoing an old payment %+v", fund)
	}
}
