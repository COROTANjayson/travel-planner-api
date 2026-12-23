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
	"sync"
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

func TestPersonalExpenses(t *testing.T) {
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
		if err := pool.QueryRow(ctx, "INSERT INTO users (auth_subject,display_name) VALUES ($1,$2) RETURNING id", fmt.Sprintf("personal-test|%d|%d", stamp, i), fmt.Sprintf("Traveler %d", i)).Scan(&users[i]); err != nil {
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
	trip, otherTrip := newTrip("Personal test"), newTrip("Other personal test")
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
	list := base + "/personal-expenses"
	at := func(id int64) string { return fmt.Sprintf("%s/%d", list, id) }

	var activity itinerary.Activity
	request(owner, "POST", base+"/activities", map[string]any{"title": "Reef tour", "category": "Activity", "starts_at": "2026-10-01T02:00:00Z", "ends_at": "2026-10-01T04:00:00Z"}, "", 201, &activity)
	var otherActivity itinerary.Activity
	request(owner, "POST", fmt.Sprintf("/api/v1/trips/%d/activities", otherTrip), map[string]any{"title": "Elsewhere", "category": "Activity", "starts_at": "2026-10-01T02:00:00Z", "ends_at": "2026-10-01T04:00:00Z"}, "", 201, &otherActivity)

	// A populated shared ledger, so exclusion is compared against real content.
	var cost, payment, receipt expenses.Record
	request(editor, "POST", base+"/expenses", expenses.ExpenseInput{ActivityID: activity.ID, Description: "Boat", Currency: "PHP", Amount: "10000", Date: "2026-10-01", SplitMode: "equal", Shares: []expenses.Share{{UserID: owner}, {UserID: member}}}, "shared-cost", 201, &cost)
	request(editor, "POST", base+"/expense_payments", expenses.TransactionInput{ExpenseID: cost.ID, PayerID: owner, Currency: "PHP", Amount: "10000", Date: "2026-10-01"}, "shared-payment", 201, &payment)
	request(owner, "POST", base+"/settlements", expenses.SettlementInput{PaymentID: payment.ID, FromID: member, ToID: owner, Currency: "PHP", Amount: "1000", Date: "2026-10-01"}, "shared-receipt", 201, &receipt)
	request(member, "POST", base+"/expense_loans", expenses.TransactionInput{ActivityID: activity.ID, Description: "Cash", Currency: "PHP", Amount: "500", Date: "2026-10-01", FromID: member, ToID: owner}, "shared-loan", 201, nil)
	var prepTask prep.Task
	request(owner, "POST", base+"/prep-tasks", map[string]any{"title": "Reserve boat", "kind": "one_person", "activity_id": activity.ID}, "", 201, &prepTask)
	shared := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		for _, actor := range []int64{owner, editor, member, viewer} {
			for _, path := range []string{"/expense-ledger", "/balances", "/expenses", "/expense_payments", "/expense_loans", "/settlements", "/prep-tasks", "/activities", "/members",
				fmt.Sprintf("/activities/%d", activity.ID),
				fmt.Sprintf("/expenses/%d", cost.ID),
				fmt.Sprintf("/expenses/%d/payment-status", cost.ID),
				fmt.Sprintf("/settlements/%d/history", receipt.ID)} {
				w := perform(actor, "GET", base+path, nil, "")
				if w.Code != 200 {
					t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
				}
				out[fmt.Sprintf("%d%s", actor, path)] = w.Body.String()
			}
		}
		return out
	}
	before := shared()
	unchanged := func(step string) {
		t.Helper()
		for path, body := range shared() {
			if body != before[path] {
				t.Fatalf("%s changed shared response %s:\n%s\n%s", step, path, before[path], body)
			}
		}
	}

	in := expenses.PersonalInput{ActivityID: activity.ID, Description: "  Secret coffee ", Currency: "PHP", Amount: "18000", Date: "2026-10-01"}
	records := map[int64]expenses.PersonalRecord{}
	for _, actor := range []int64{owner, editor, member, viewer} {
		// The same key is scoped to its creator, so nobody collides or learns of another's.
		var p expenses.PersonalRecord
		request(actor, "POST", list, in, "coffee", 201, &p)
		if p.CreatorID != actor || p.TripID != trip || p.Version != 1 || p.Description != "Secret coffee" || p.ActivityID != activity.ID || p.ActivityName != "Reef tour" || p.Amount != "18000" || p.Date != "2026-10-01" {
			t.Fatalf("bad record: %+v", p)
		}
		records[actor] = p
	}
	if w := perform(viewer, "POST", list, in, "location"); w.Header().Get("Location") == "" {
		t.Fatal("creation needs a Location")
	} else {
		var p expenses.PersonalRecord
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		request(viewer, "DELETE", at(p.ID)+"?version=1", nil, "", 204, nil)
	}
	unchanged("creation")

	// Creator isolation, including direct IDs, for every role.
	for actor := range records {
		var mine []expenses.PersonalRecord
		request(actor, "GET", list, nil, "", 200, &mine)
		if len(mine) != 1 || mine[0].ID != records[actor].ID {
			t.Fatalf("user %d sees %+v", actor, mine)
		}
		for creator, p := range records {
			if creator == actor {
				request(actor, "GET", at(p.ID), nil, "", 200, nil)
				continue
			}
			steal := in
			steal.Version = p.Version
			request(actor, "GET", at(p.ID), nil, "", 404, nil)
			request(actor, "PUT", at(p.ID), steal, "", 404, nil)
			steal.Version = 99
			request(actor, "PUT", at(p.ID), steal, "", 404, nil)
			request(actor, "DELETE", at(p.ID)+"?version=1", nil, "", 404, nil)
			request(actor, "DELETE", at(p.ID)+"?version=99", nil, "", 404, nil)
		}
		// A real record addressed through another trip stays hidden.
		request(actor, "GET", fmt.Sprintf("/api/v1/trips/%d/personal-expenses/%d", otherTrip, records[actor].ID), nil, "", 404, nil)
		// Personal IDs never resolve as shared records or the reverse.
		request(actor, "GET", fmt.Sprintf("%s/%d", list, 1<<62), nil, "", 404, nil)
	}
	request(outsider, "GET", list, nil, "", 404, nil)
	request(outsider, "POST", list, in, "outsider", 404, nil)
	request(outsider, "GET", at(records[member].ID), nil, "", 404, nil)

	// Viewers manage their own records but still cannot write shared money.
	edit := in
	edit.Amount, edit.Version = "19000", 1
	var saved expenses.PersonalRecord
	request(viewer, "PUT", at(records[viewer].ID), edit, "", 200, &saved)
	if saved.Amount != "19000" || saved.Version != 2 || saved.CreatorID != viewer {
		t.Fatalf("viewer update: %+v", saved)
	}
	request(viewer, "POST", base+"/expenses", expenses.ExpenseInput{ActivityID: activity.ID, Description: "No", Currency: "PHP", Amount: "1", Date: "2026-10-01", SplitMode: "equal", Shares: []expenses.Share{{UserID: viewer}}}, "viewer-cost", 403, nil)
	request(viewer, "POST", base+"/expense_loans", expenses.TransactionInput{ActivityID: activity.ID, Description: "No", Currency: "PHP", Amount: "1", Date: "2026-10-01", FromID: viewer, ToID: owner}, "viewer-loan", 403, nil)

	// Stale versions.
	request(viewer, "PUT", at(saved.ID), edit, "", 409, nil)
	request(viewer, "DELETE", at(saved.ID)+"?version=1", nil, "", 409, nil)
	request(viewer, "DELETE", at(saved.ID), nil, "", 400, nil)
	request(viewer, "DELETE", at(saved.ID)+"?version=0", nil, "", 400, nil)
	edit.Version = 0
	request(viewer, "PUT", at(saved.ID), edit, "", 400, nil)

	// Retries return the same record; changed or deleted submissions conflict.
	var retry expenses.PersonalRecord
	request(member, "POST", list, in, "coffee", 200, &retry)
	if retry.ID != records[member].ID {
		t.Fatal("retry duplicated a personal expense")
	}
	trimmed := in
	trimmed.Description = "Secret coffee"
	request(member, "POST", list, trimmed, "coffee", 200, nil)
	changed := in
	changed.Amount = "1"
	request(member, "POST", list, changed, "coffee", 409, nil)
	request(member, "POST", list, in, "", 400, nil)
	request(member, "POST", list, in, strings.Repeat("k", 129), 400, nil)
	var wait sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		wait.Add(1)
		go func() {
			defer wait.Done()
			codes[i] = perform(member, "POST", list, in, "race").Code
		}()
	}
	wait.Wait()
	creations := 0
	for _, code := range codes {
		if code == 201 {
			creations++
		} else if code != 200 {
			t.Fatalf("concurrent retry: %v", codes)
		}
	}
	if creations != 1 {
		t.Fatalf("concurrent retries created %d records", creations)
	}

	// Validation, including server-owned and shared-only fields.
	for name, body := range map[string]map[string]any{
		"creator":     {"created_by_user_id": owner},
		"trip":        {"trip_id": otherTrip},
		"payer":       {"payer_user_id": owner},
		"shares":      {"shares": []map[string]any{{"user_id": owner}}},
		"name":        {"activity_name": "Forged"},
		"prep":        {"prep_task_id": prepTask.ID},
		"zero":        {"amount_minor": "0"},
		"negative":    {"amount_minor": "-1"},
		"decimal":     {"amount_minor": "1.5"},
		"number":      {"amount_minor": 1},
		"overflow":    {"amount_minor": "9223372036854775808"},
		"currency":    {"currency": "XYZ"},
		"date":        {"incurred_on": "2026-02-30"},
		"blank":       {"description": "   "},
		"long":        {"description": strings.Repeat("é", 201)},
		"other trip":  {"activity_id": otherActivity.ID},
		"no activity": {"activity_id": -1},
		"version":     {"version": 1},
	} {
		payload := map[string]any{"description": "Coffee", "currency": "PHP", "amount_minor": "1", "incurred_on": "2026-10-01"}
		for k, v := range body {
			payload[k] = v
		}
		if w := perform(member, "POST", list, payload, "invalid-"+name); w.Code != 400 {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	request(member, "GET", list+"?limit=101", nil, "", 400, nil)
	request(member, "GET", list+"?currency=XYZ", nil, "", 400, nil)
	request(member, "GET", list+"/0", nil, "", 400, nil)

	// Order, pagination and currency filtering happen after creator filtering.
	later := expenses.PersonalInput{Description: "Later", Currency: "JPY", Amount: "9223372036854775807", Date: "2026-10-03"}
	var jpy expenses.PersonalRecord
	request(member, "POST", list, later, "later", 201, &jpy)
	var page []expenses.PersonalRecord
	request(member, "GET", list+"?limit=1", nil, "", 200, &page)
	if len(page) != 1 || page[0].ID != jpy.ID || page[0].ActivityName != "" {
		t.Fatalf("first page: %+v", page)
	}
	request(member, "GET", list+"?currency=JPY", nil, "", 200, &page)
	if len(page) != 1 || page[0].Amount != "9223372036854775807" {
		t.Fatalf("currency filter: %+v", page)
	}
	request(member, "GET", list+"?currency=USD", nil, "", 200, &page)
	if page == nil || len(page) != 0 {
		t.Fatalf("empty list: %+v", page)
	}
	unchanged("personal writes")

	// Deleting keeps the key reserved and hides the record.
	request(member, "DELETE", at(jpy.ID)+"?version=1", nil, "", 204, nil)
	request(member, "GET", at(jpy.ID), nil, "", 404, nil)
	request(member, "DELETE", at(jpy.ID)+"?version=2", nil, "", 404, nil)
	request(member, "POST", list, later, "later", 409, nil)
	var retained bool
	if err := pool.QueryRow(ctx, `SELECT deleted_at IS NOT NULL FROM personal_expenses WHERE id=$1`, jpy.ID).Scan(&retained); err != nil || !retained {
		t.Fatalf("personal expense must be soft-deleted: %v %v", retained, err)
	}
	unchanged("deletion")

	// Losing membership hides even one's own records; rejoining restores them.
	request(owner, "DELETE", fmt.Sprintf("%s/members/%d", base, viewer), nil, "", 204, nil)
	request(viewer, "GET", list, nil, "", 404, nil)
	request(viewer, "GET", at(saved.ID), nil, "", 404, nil)
	edit.Version = saved.Version
	request(viewer, "PUT", at(saved.ID), edit, "", 404, nil)
	request(viewer, "DELETE", fmt.Sprintf("%s?version=%d", at(saved.ID), saved.Version), nil, "", 404, nil)
	request(viewer, "POST", list, in, "coffee", 404, nil)
	request(owner, "GET", at(saved.ID), nil, "", 404, nil)
	if _, err := pool.Exec(ctx, "INSERT INTO trip_members (trip_id,user_id,role) VALUES ($1,$2,'viewer')", trip, viewer); err != nil {
		t.Fatal(err)
	}
	request(viewer, "GET", at(saved.ID), nil, "", 200, nil)
	// Transferring ownership never transfers private records.
	request(owner, "POST", base+"/transfer-ownership", map[string]int64{"user_id": editor}, "", 204, nil)
	request(editor, "GET", at(records[owner].ID), nil, "", 404, nil)
	request(owner, "GET", at(records[owner].ID), nil, "", 200, nil)

	// The last activity title and category survive a rename, deletion and later edits.
	request(editor, "PUT", fmt.Sprintf("%s/activities/%d", base, activity.ID), map[string]any{"version": activity.Version, "title": "Coral tour", "category": "Water", "starts_at": "2026-10-01T02:00:00Z", "ends_at": "2026-10-01T04:00:00Z"}, "", 200, nil)
	var kept expenses.PersonalRecord
	request(member, "GET", at(records[member].ID), nil, "", 200, &kept)
	if kept.ActivityName != "Coral tour" || kept.ActivityCategory != "Water" {
		t.Fatalf("rename: %+v", kept)
	}
	clear := in
	clear.ActivityID, clear.Version = 0, kept.Version
	var cleared expenses.PersonalRecord
	request(member, "PUT", at(kept.ID), clear, "", 200, &cleared)
	if cleared.ActivityID != 0 || cleared.ActivityName != "Coral tour" || cleared.ActivityCategory != "Water" {
		t.Fatalf("cleared link lost its title: %+v", cleared)
	}
	request(editor, "DELETE", fmt.Sprintf("%s/activities/%d", base, activity.ID), nil, "", 204, nil)
	var detached expenses.PersonalRecord
	request(viewer, "GET", at(saved.ID), nil, "", 200, &detached)
	if detached.ActivityID != 0 || detached.ActivityName != "Coral tour" || detached.ActivityCategory != "Water" {
		t.Fatalf("activity deletion lost its title: %+v", detached)
	}
	clear.Version = detached.Version
	request(viewer, "PUT", at(detached.ID), clear, "", 200, &detached)
	if detached.ActivityName != "Coral tour" || detached.ActivityCategory != "Water" {
		t.Fatalf("editing a detached expense lost its title: %+v", detached)
	}
	stale := in
	stale.Version = detached.Version
	request(viewer, "PUT", at(detached.ID), stale, "", 400, nil)

	// Trip deletion removes private records with everything else.
	request(editor, "DELETE", base, nil, "", 204, nil)
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM personal_expenses WHERE trip_id=$1`, trip).Scan(&left); err != nil || left != 0 {
		t.Fatalf("trip deletion left %d private records: %v", left, err)
	}
}
