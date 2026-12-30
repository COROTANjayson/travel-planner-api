package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/auth"
	"travel-planner/travel-planner-api/internal/database"
	"travel-planner/travel-planner-api/internal/expenses"
	"travel-planner/travel-planner-api/internal/itinerary"
	"travel-planner/travel-planner-api/internal/memberships"
	"travel-planner/travel-planner-api/internal/prep"
	"travel-planner/travel-planner-api/internal/server"
	"travel-planner/travel-planner-api/internal/templates"
	"travel-planner/travel-planner-api/internal/trips"
)

func TestTripTemplates(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to a migrated database ending in _test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var databaseName string
	if err := pool.QueryRow(ctx, "SELECT current_database()").Scan(&databaseName); err != nil || !strings.HasSuffix(databaseName, "_test") {
		t.Fatalf("integration database must end in _test: %q, %v", databaseName, err)
	}

	prefix := fmt.Sprintf("templates|%d", time.Now().UnixNano())
	users := map[int64]auth.User{}
	addUser := func(name string) int64 {
		t.Helper()
		var user auth.User
		if err := pool.QueryRow(ctx, `INSERT INTO users (auth_subject,email,email_verified,display_name)
			VALUES ($1,$2,true,$3) RETURNING id,email,email_verified,display_name,created_at,updated_at`,
			prefix+"|"+name, name+"@example.com", name).Scan(&user.ID, &user.Email, &user.EmailVerified, &user.DisplayName, &user.CreatedAt, &user.UpdatedAt); err != nil {
			t.Fatal(err)
		}
		users[user.ID] = user
		return user.ID
	}
	ownerID, editorID, viewerID, outsiderID := addUser("owner"), addUser("editor"), addUser("viewer"), addUser("outsider")
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		cleanupPool, err := database.Open(cleanupCtx, url)
		if err != nil {
			t.Error(err)
			return
		}
		defer cleanupPool.Close()
		for _, q := range []string{
			"DELETE FROM trips WHERE owner_user_id IN (SELECT id FROM users WHERE auth_subject LIKE $1)",
			"DELETE FROM users WHERE auth_subject LIKE $1",
		} {
			if _, err := cleanupPool.Exec(cleanupCtx, q, prefix+"|%"); err != nil {
				t.Error(err)
			}
		}
	})

	identity := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, _ := strconv.ParseInt(r.Header.Get("X-Test-User-ID"), 10, 64)
			user, ok := users[id]
			if !ok {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), user)))
		})
	}
	authz := memberships.NewService(memberships.NewRepository(pool)).WithJoinLinkSecret([]byte("integration-test-secret-0123456789"))
	handler := server.Router(
		trips.NewService(trips.NewRepository(pool), authz),
		itinerary.NewService(itinerary.NewRepository(pool), authz),
		authz, expenses.NewService(expenses.NewRepository(pool), authz),
		prep.NewService(prep.NewRepository(pool), authz),
		identity, nil, nil,
		templates.NewService(templates.NewRepository(pool)),
	)
	request := func(userID int64, method, path string, body any, want int, target any) {
		t.Helper()
		payload, _ := json.Marshal(body)
		if body == nil {
			payload = nil
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewReader(payload)).WithContext(ctx)
		req.Header.Set("X-Test-User-ID", strconv.FormatInt(userID, 10))
		req.Header.Set("Idempotency-Key", fmt.Sprintf("tpl-%d", time.Now().UnixNano()))
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("user %d %s %s: got %d, want %d: %s", userID, method, path, w.Code, want, w.Body.String())
		}
		if target != nil {
			if err := json.Unmarshal(w.Body.Bytes(), target); err != nil {
				t.Fatal(err)
			}
		}
	}

	placeID := destinationFixture(t, ctx, pool, url)
	var trip trips.Trip
	request(ownerID, http.MethodPost, "/api/v1/trips", trips.Input{Name: "Source trip", DestinationPlaceID: &placeID, StartDate: "2026-10-01", EndDate: "2026-10-03"}, http.StatusCreated, &trip)
	for userID, role := range map[int64]string{editorID: "editor", viewerID: "viewer"} {
		if _, err := pool.Exec(ctx, "INSERT INTO trip_members (trip_id,user_id,role) VALUES ($1,$2,$3)", trip.ID, userID, role); err != nil {
			t.Fatal(err)
		}
	}
	zone, err := time.LoadLocation(trip.TimeZone)
	if err != nil {
		t.Fatal(err)
	}
	var activity itinerary.Activity
	startsAt := time.Date(2026, 10, 2, 9, 0, 0, 0, zone)
	request(ownerID, http.MethodPost, fmt.Sprintf("/api/v1/trips/%d/activities", trip.ID), itinerary.Input{
		Title: "Museum", StartsAt: startsAt, EndsAt: startsAt.Add(90 * time.Minute), TimeZone: trip.TimeZone, Notes: "booking code SECRET",
		Checklist: &[]itinerary.ChecklistItem{{Text: "tickets", Done: true}},
	}, http.StatusCreated, &activity)
	var task prep.Task
	date, dueDate := "2026-10-01", "2026-09-21"
	request(ownerID, http.MethodPost, fmt.Sprintf("/api/v1/trips/%d/prep-tasks", trip.ID), prep.CreateInput{
		Title: "Buy tickets", Kind: prep.KindOnePerson, AssigneeUserID: &editorID, ActivityID: &activity.ID, Date: &date, DueDate: &dueDate,
	}, http.StatusCreated, &task)
	hash := bytes.Repeat([]byte{1}, 32)
	for i, q := range []string{
		"INSERT INTO expenses (trip_id,created_by_user_id,payer_user_id,description,currency,amount_minor,incurred_on,split_mode,idempotency_key,request_hash,activity_id) VALUES ($1,$2,$2,'Tickets','EUR',3000,'2026-10-02','equal',$3,$4,$5)",
		"INSERT INTO expenses (trip_id,created_by_user_id,payer_user_id,description,currency,amount_minor,incurred_on,split_mode,idempotency_key,request_hash) VALUES ($1,$2,$2,'Unlinked','EUR',100,'2026-10-02','equal',$3,$4)",
		"INSERT INTO expenses (trip_id,created_by_user_id,payer_user_id,description,currency,amount_minor,incurred_on,split_mode,idempotency_key,request_hash,activity_id,deleted_at) VALUES ($1,$2,$2,'Deleted','EUR',100,'2026-10-02','equal',$3,$4,$5,now())",
	} {
		args := []any{trip.ID, ownerID, fmt.Sprintf("tpl-%d", i), hash}
		if strings.Contains(q, "activity_id") {
			args = append(args, activity.ID)
		}
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	// A per-person cost stores everyone's total; the template keeps one person's part.
	request(ownerID, http.MethodPost, fmt.Sprintf("/api/v1/trips/%d/expenses", trip.ID), expenses.ExpenseInput{
		ActivityID: activity.ID, AmountBasis: "per_person", Description: "Entry", Currency: "EUR", Amount: "4000", Date: "2026-10-02",
		SplitMode: "equal", Shares: []expenses.Share{{UserID: ownerID}, {UserID: editorID}},
	}, http.StatusCreated, nil)

	save := fmt.Sprintf("/api/v1/trips/%d/templates", trip.ID)
	request(viewerID, http.MethodPost, save, templates.SaveInput{Name: "No"}, http.StatusForbidden, nil)
	request(outsiderID, http.MethodPost, save, templates.SaveInput{Name: "No"}, http.StatusNotFound, nil)
	var tpl templates.Template
	request(editorID, http.MethodPost, save, templates.SaveInput{Name: "Bad cover", Cover: "volcano"}, http.StatusBadRequest, nil)
	request(editorID, http.MethodPost, save, templates.SaveInput{Name: " Weekend ", Description: "Three days", Cover: "temple"}, http.StatusCreated, &tpl)
	if tpl.Cover == nil || *tpl.Cover != "temple" {
		t.Fatalf("saved cover = %v", tpl.Cover)
	}
	c := tpl.Content
	if tpl.Name != "Weekend" || tpl.DayCount != 3 || tpl.GroupSize != 2 || tpl.Visibility != "private" || tpl.AuthorUserID != editorID {
		t.Fatalf("template = %+v", tpl)
	}
	if len(c.Activities) != 1 || c.Activities[0].Day != 2 || c.Activities[0].StartTime != "09:00" || c.Activities[0].DurationMinutes != 90 || c.Activities[0].Checklist[0] != "tickets" {
		t.Fatalf("activities = %+v", c.Activities)
	}
	if len(c.Prep) != 1 || *c.Prep[0].DayOffset != 0 || *c.Prep[0].DueOffset != -10 || *c.Prep[0].ActivityRef != 0 {
		t.Fatalf("prep = %+v", c.Prep)
	}
	if len(c.Costs) != 2 || c.Costs[0].Description != "Tickets" || c.Costs[0].Amount != "3000" || c.Costs[1].Amount != "2000" || c.Costs[1].Basis != "per_person" {
		t.Fatalf("costs = %+v", c.Costs)
	}
	var raw map[string]any
	request(editorID, http.MethodGet, fmt.Sprintf("/api/v1/templates/%d", tpl.ID), nil, http.StatusOK, &raw)
	if body, _ := json.Marshal(raw); bytes.Contains(body, []byte("SECRET")) || bytes.Contains(body, []byte("assignee")) || bytes.Contains(body, []byte("@example.com")) {
		t.Fatalf("template leaks private data: %s", body)
	}

	// Only the author sees, edits or uses the template.
	path := fmt.Sprintf("/api/v1/templates/%d", tpl.ID)
	request(ownerID, http.MethodGet, path, nil, http.StatusNotFound, nil)
	request(ownerID, http.MethodPost, path+"/trips", templates.UseInput{StartDate: "2027-01-01"}, http.StatusNotFound, nil)
	var list []templates.Template
	request(editorID, http.MethodGet, "/api/v1/templates", nil, http.StatusOK, &list)
	if len(list) != 1 || list[0].Content != nil {
		t.Fatalf("list = %+v", list)
	}
	if !list[0].IsMine || list[0].Author.DisplayName != "editor" || len(list[0].CostEach) != 1 || list[0].CostEach[0] != (templates.Money{Currency: "EUR", Amount: "3500"}) {
		t.Fatalf("list item = %+v", list[0])
	}
	request(editorID, http.MethodPatch, path, templates.SaveInput{Name: "Renamed", Cover: "volcano"}, http.StatusBadRequest, nil)
	request(editorID, http.MethodPatch, path, templates.SaveInput{Name: "Renamed", Cover: "coast"}, http.StatusOK, &tpl)
	if tpl.Cover == nil || *tpl.Cover != "coast" {
		t.Fatalf("edited cover = %v", tpl.Cover)
	}
	// PATCH replaces every field: no cover means the app suggests one again.
	request(editorID, http.MethodPatch, path, templates.SaveInput{Name: "Renamed"}, http.StatusOK, &tpl)
	if tpl.Cover != nil {
		t.Fatalf("cleared cover = %v", *tpl.Cover)
	}

	// Discover lists public templates only; anyone signed in can open them, only the author can change them.
	has := func(userID int64, query string) *templates.Template {
		t.Helper()
		var found []templates.Template
		request(userID, http.MethodGet, "/api/v1/templates?limit=100&scope=discover"+query, nil, http.StatusOK, &found)
		for i := range found {
			if found[i].ID == tpl.ID {
				return &found[i]
			}
		}
		return nil
	}
	if has(ownerID, "&q=renamed") != nil {
		t.Fatal("private template is in discover")
	}
	if _, err := pool.Exec(ctx, "UPDATE trip_templates SET visibility='public' WHERE id=$1", tpl.ID); err != nil {
		t.Fatal(err)
	}
	if got := has(ownerID, "&q=RENAMED&days=short"); got == nil || got.IsMine || got.Author.DisplayName != "editor" || got.Content != nil {
		t.Fatalf("public template in discover = %+v", got)
	}
	if has(ownerID, "&days=long") != nil || has(ownerID, "&q=no-such-place") != nil {
		t.Fatal("discover filters let the template through")
	}
	var public templates.Template
	request(outsiderID, http.MethodGet, path, nil, http.StatusOK, &public)
	if public.IsMine || public.Content == nil || len(public.CostEach) != 1 {
		t.Fatalf("public template for outsider = %+v", public)
	}
	request(outsiderID, http.MethodPatch, path, templates.SaveInput{Name: "Mine now"}, http.StatusNotFound, nil)
	request(outsiderID, http.MethodDelete, path, nil, http.StatusNotFound, nil)
	request(outsiderID, http.MethodGet, "/api/v1/templates?scope=everyone", nil, http.StatusBadRequest, nil)
	request(outsiderID, http.MethodGet, "/api/v1/templates?days=week", nil, http.StatusBadRequest, nil)
	if _, err := pool.Exec(ctx, "UPDATE trip_templates SET visibility='private' WHERE id=$1", tpl.ID); err != nil {
		t.Fatal(err)
	}
	request(outsiderID, http.MethodGet, path, nil, http.StatusNotFound, nil)

	// Sharing with everyone: only the trip's owner, after checking what people will see.
	request(editorID, http.MethodPost, save, templates.SaveInput{Name: "Public", Visibility: "public"}, http.StatusForbidden, nil)
	request(ownerID, http.MethodPost, save, templates.SaveInput{Name: "Public", Visibility: "everyone"}, http.StatusBadRequest, nil)
	previewPath := save + "/preview"
	request(viewerID, http.MethodGet, previewPath, nil, http.StatusForbidden, nil)
	request(outsiderID, http.MethodGet, previewPath, nil, http.StatusNotFound, nil)
	var preview templates.Preview
	request(ownerID, http.MethodGet, previewPath, nil, http.StatusOK, &preview)
	pc := preview.Content
	if preview.DayCount != 3 || preview.GroupSize != 2 || len(pc.Activities) != 1 || pc.Activities[0].ID != activity.ID || len(pc.Prep) != 1 || pc.Prep[0].ID != task.ID || len(pc.Costs) != 2 || pc.Costs[1].Amount != "2000" {
		t.Fatalf("preview = %+v", preview)
	}
	ticketsID := pc.Costs[0].ID
	keep := &templates.Keep{ActivityIDs: []int64{activity.ID}, PrepIDs: []int64{task.ID}, ExpenseIDs: []int64{ticketsID}}
	request(ownerID, http.MethodPost, save, templates.SaveInput{Name: "Shared weekend", Visibility: "public", Keep: keep}, http.StatusBadRequest, nil)
	// The trip changing after the review refuses the share until it is checked again.
	var late itinerary.Activity
	request(ownerID, http.MethodPost, fmt.Sprintf("/api/v1/trips/%d/activities", trip.ID), itinerary.Input{
		Title: "Added after the review", StartsAt: startsAt.Add(3 * time.Hour), EndsAt: startsAt.Add(4 * time.Hour), TimeZone: trip.TimeZone,
	}, http.StatusCreated, &late)
	request(ownerID, http.MethodPost, save, templates.SaveInput{Name: "Shared weekend", Visibility: "public", Keep: keep, Fingerprint: preview.Fingerprint}, http.StatusConflict, nil)
	var again templates.Preview
	request(ownerID, http.MethodGet, previewPath, nil, http.StatusOK, &again)
	if again.Fingerprint == "" || again.Fingerprint == preview.Fingerprint || len(again.Content.Activities) != 2 {
		t.Fatalf("preview after a change = %+v", again)
	}
	// Checked again: the new activity is not named, so it is not shared.
	var shared templates.Template
	request(ownerID, http.MethodPost, save, templates.SaveInput{Name: "Shared weekend", Visibility: "public", Keep: keep, Fingerprint: again.Fingerprint}, http.StatusCreated, &shared)
	sharedPath := fmt.Sprintf("/api/v1/templates/%d", shared.ID)
	var seen templates.Template
	request(outsiderID, http.MethodGet, sharedPath, nil, http.StatusOK, &seen)
	sc := seen.Content
	if seen.Visibility != "public" || len(sc.Activities) != 1 || len(sc.Activities[0].Checklist) != 0 || len(sc.Costs) != 1 || sc.Costs[0].Description != "Tickets" || len(sc.Prep) != 1 {
		t.Fatalf("shared template = %+v", seen)
	}
	if body, _ := json.Marshal(sc); bytes.Contains(body, []byte(`"id"`)) {
		t.Fatalf("saved content keeps trip ids: %s", body)
	}
	// Leaving out the activity takes its costs; its prep task stays, unlinked.
	var bare templates.Template
	request(ownerID, http.MethodPost, save, templates.SaveInput{Name: "Bare", Keep: &templates.Keep{PrepIDs: []int64{task.ID}, ExpenseIDs: []int64{ticketsID}}, Fingerprint: again.Fingerprint}, http.StatusCreated, &bare)
	if bc := bare.Content; bare.Visibility != "private" || len(bc.Activities) != 0 || len(bc.Costs) != 0 || len(bc.Prep) != 1 || bc.Prep[0].ActivityRef != nil {
		t.Fatalf("bare template = %+v", bare)
	}
	inDiscover := func(id int64) bool {
		t.Helper()
		var found []templates.Template
		request(outsiderID, http.MethodGet, "/api/v1/templates?limit=100&scope=discover&q=shared+weekend", nil, http.StatusOK, &found)
		for _, f := range found {
			if f.ID == id {
				return true
			}
		}
		return false
	}
	if !inDiscover(shared.ID) {
		t.Fatal("shared template missing from discover")
	}
	var fromShared map[string]int64
	request(outsiderID, http.MethodPost, sharedPath+"/trips", templates.UseInput{StartDate: "2027-03-01"}, http.StatusCreated, &fromShared)

	// Editing keeps sharing unless asked; it can stop sharing but never start it.
	request(ownerID, http.MethodPatch, sharedPath, templates.SaveInput{Name: "Shared weekend", Cover: "city"}, http.StatusOK, &seen)
	if seen.Visibility != "public" {
		t.Fatalf("edit without visibility = %q", seen.Visibility)
	}
	request(ownerID, http.MethodPatch, sharedPath, templates.SaveInput{Name: "Shared weekend", Visibility: "public", Keep: &templates.Keep{}}, http.StatusBadRequest, nil)
	request(outsiderID, http.MethodPatch, sharedPath, templates.SaveInput{Name: "Mine", Visibility: "public"}, http.StatusNotFound, nil)
	request(ownerID, http.MethodPatch, sharedPath, templates.SaveInput{Name: "Shared weekend", Visibility: "private"}, http.StatusOK, &seen)
	if seen.Visibility != "private" || inDiscover(shared.ID) {
		t.Fatalf("after stop sharing = %q", seen.Visibility)
	}
	request(outsiderID, http.MethodGet, sharedPath, nil, http.StatusNotFound, nil)
	request(outsiderID, http.MethodGet, fmt.Sprintf("/api/v1/trips/%d", fromShared["trip_id"]), nil, http.StatusOK, nil)
	request(ownerID, http.MethodPatch, sharedPath, templates.SaveInput{Name: "Shared weekend", Visibility: "public"}, http.StatusConflict, nil)
	request(ownerID, http.MethodPatch, fmt.Sprintf("/api/v1/templates/%d", bare.ID), templates.SaveInput{Name: "Bare", Visibility: "public"}, http.StatusConflict, nil)
	// The write itself never makes a template public, so a PATCH racing "stop sharing" can't undo it.
	if racing, err := templates.NewRepository(pool).Update(ctx, ownerID, bare.ID, templates.SaveInput{Name: "Bare", Visibility: "public"}); err != nil || racing.Visibility != "private" {
		t.Fatalf("racing public PATCH = %+v, %v", racing, err)
	}
	// A trip longer than a template allows is a clear 400, not a database error.
	var long trips.Trip
	request(ownerID, http.MethodPost, "/api/v1/trips", trips.Input{Name: "Decade", DestinationPlaceID: &placeID, StartDate: "2026-01-01", EndDate: "2036-12-31"}, http.StatusCreated, &long)
	request(ownerID, http.MethodPost, fmt.Sprintf("/api/v1/trips/%d/templates", long.ID), templates.SaveInput{Name: "Decade"}, http.StatusBadRequest, nil)
	// Deleting the source trip keeps the template.
	request(ownerID, http.MethodDelete, fmt.Sprintf("/api/v1/trips/%d", trip.ID), nil, http.StatusNoContent, nil)
	request(editorID, http.MethodGet, path, nil, http.StatusOK, &tpl)
	if tpl.SourceTripID != nil || tpl.Name != "Renamed" {
		t.Fatalf("after trip delete = %+v", tpl)
	}

	var created map[string]int64
	request(editorID, http.MethodPost, path+"/trips", templates.UseInput{StartDate: "2027-01-01"}, http.StatusCreated, &created)
	newTrip := created["trip_id"]
	var got trips.Trip
	request(editorID, http.MethodGet, fmt.Sprintf("/api/v1/trips/%d", newTrip), nil, http.StatusOK, &got)
	if got.Name != "Renamed" || got.StartDate != "2027-01-01" || got.EndDate != "2027-01-03" || got.SourceTemplateID == nil || *got.SourceTemplateID != tpl.ID {
		t.Fatalf("new trip = %+v", got)
	}
	var activities []itinerary.Activity
	request(editorID, http.MethodGet, fmt.Sprintf("/api/v1/trips/%d/activities", newTrip), nil, http.StatusOK, &activities)
	if len(activities) != 1 || !activities[0].StartsAt.Equal(time.Date(2027, 1, 2, 9, 0, 0, 0, zone)) || activities[0].Notes != "" || (*activities[0].Checklist)[0].Done {
		t.Fatalf("new activities = %+v", activities)
	}
	var tasks []prep.Task
	request(editorID, http.MethodGet, fmt.Sprintf("/api/v1/trips/%d/prep-tasks", newTrip), nil, http.StatusOK, &tasks)
	if len(tasks) != 1 || tasks[0].Assignee != nil || *tasks[0].Date != "2027-01-01" || *tasks[0].DueDate != "2026-12-22" || tasks[0].Activity == nil || tasks[0].Activity.ID != activities[0].ID {
		t.Fatalf("new prep = %+v", tasks)
	}
	var expenseCount int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM expenses WHERE trip_id=$1", newTrip).Scan(&expenseCount); err != nil || expenseCount != 0 {
		t.Fatalf("new trip expenses = %d, %v", expenseCount, err)
	}
	request(editorID, http.MethodPost, path+"/trips", templates.UseInput{StartDate: "Jan 1"}, http.StatusBadRequest, nil)

	// Anyone can start a trip from a public template, under their own name, bringing the costs as estimates.
	if _, err := pool.Exec(ctx, "UPDATE trip_templates SET visibility='public' WHERE id=$1", tpl.ID); err != nil {
		t.Fatal(err)
	}
	request(outsiderID, http.MethodPost, path+"/trips", templates.UseInput{StartDate: "2027-02-01", Name: strings.Repeat("x", 201)}, http.StatusBadRequest, nil)
	request(outsiderID, http.MethodPost, path+"/trips", templates.UseInput{StartDate: "2027-02-01", Name: " Our trip ", BringCosts: true}, http.StatusCreated, &created)
	costTrip := created["trip_id"]
	tripPath := fmt.Sprintf("/api/v1/trips/%d", costTrip)
	request(outsiderID, http.MethodGet, tripPath, nil, http.StatusOK, &got)
	if got.Name != "Our trip" {
		t.Fatalf("named trip = %+v", got)
	}
	// Each line: description, total, estimate, no payer, shares by user.
	costs := func() string {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT e.description||' '||e.amount_minor||' '||e.estimate||' '||(e.payer_user_id IS NULL)||' '||
			coalesce(string_agg(s.user_id||'='||s.amount_minor, ',' ORDER BY s.user_id), '')
			FROM expenses e LEFT JOIN expense_shares s ON s.expense_id=e.id WHERE e.trip_id=$1 AND e.deleted_at IS NULL GROUP BY e.id ORDER BY e.id`, costTrip)
		if err != nil {
			t.Fatal(err)
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(lines, "; ")
	}
	wantCosts := func(format string, ids ...any) {
		t.Helper()
		if got, want := costs(), fmt.Sprintf(format, ids...); got != want {
			t.Fatalf("costs:\n got %s\nwant %s", got, want)
		}
	}
	o, me, v, ed := ownerID, outsiderID, viewerID, editorID
	wantCosts("Tickets 3000 true true %d=3000; Entry 2000 true true %d=2000", me, me)
	invite := func(userID int64, email string, role memberships.Role) {
		t.Helper()
		var inv memberships.Invitation
		request(outsiderID, http.MethodPost, tripPath+"/invitations", memberships.InvitationInput{Email: email, Role: role}, http.StatusCreated, &inv)
		request(userID, http.MethodPost, "/api/v1/invitations/accept", memberships.AcceptInput{Token: inv.Token}, http.StatusOK, nil)
	}
	// Joining re-splits equally; a per-person cost grows with the headcount. Viewers don't share.
	invite(ownerID, "owner@example.com", memberships.RoleMember)
	wantCosts("Tickets 3000 true true %d=1500,%d=1500; Entry 4000 true true %d=2000,%d=2000", o, me, o, me)
	invite(viewerID, "viewer@example.com", memberships.RoleViewer)
	wantCosts("Tickets 3000 true true %d=1500,%d=1500; Entry 4000 true true %d=2000,%d=2000", o, me, o, me)

	// Editing an estimate freezes its split.
	var ids []int64
	rows, err := pool.Query(ctx, "SELECT id FROM expenses WHERE trip_id=$1 ORDER BY id", costTrip)
	if err == nil {
		ids, err = pgx.CollectRows(rows, pgx.RowTo[int64])
	}
	if err != nil || len(ids) != 2 {
		t.Fatalf("estimate ids = %v, %v", ids, err)
	}
	var tickets expenses.Record
	request(outsiderID, http.MethodGet, fmt.Sprintf("%s/expenses/%d", tripPath, ids[0]), nil, http.StatusOK, &tickets)
	if !tickets.Estimate || !tickets.FromTemplate {
		t.Fatalf("a copied cost should say it is a template's estimate: %+v", tickets)
	}
	request(outsiderID, http.MethodPut, fmt.Sprintf("%s/expenses/%d", tripPath, ids[0]), expenses.ExpenseInput{
		ActivityID: tickets.ActivityID, AmountBasis: tickets.AmountBasis, Description: "Tickets", Currency: "EUR", Amount: "3000", Date: tickets.Date,
		SplitMode: "equal", Shares: []expenses.Share{{UserID: outsiderID}}, Version: tickets.Version,
	}, http.StatusOK, nil)
	wantCosts("Tickets 3000 false true %d=3000; Entry 4000 true true %d=2000,%d=2000", me, o, me)
	invite(editorID, "editor@example.com", memberships.RoleMember)
	wantCosts("Tickets 3000 false true %d=3000; Entry 6000 true true %d=2000,%d=2000,%d=2000", me, o, ed, me)
	request(outsiderID, http.MethodDelete, fmt.Sprintf("%s/members/%d", tripPath, editorID), nil, http.StatusNoContent, nil)
	wantCosts("Tickets 3000 false true %d=3000; Entry 4000 true true %d=2000,%d=2000", me, o, me)
	request(outsiderID, http.MethodPut, fmt.Sprintf("%s/members/%d", tripPath, viewerID), memberships.RoleInput{Role: memberships.RoleMember}, http.StatusOK, nil)
	wantCosts("Tickets 3000 false true %d=3000; Entry 6000 true true %d=2000,%d=2000,%d=2000", me, o, v, me)

	// Joining by link re-splits, and so does handing the trip to a viewer, who then shares.
	var link memberships.JoinLink
	request(outsiderID, http.MethodPost, tripPath+"/join-link", memberships.JoinLinkInput{Role: memberships.RoleMember}, http.StatusCreated, &link)
	request(editorID, http.MethodPost, "/api/v1/join", memberships.AcceptInput{Token: link.Token}, http.StatusOK, nil)
	wantCosts("Tickets 3000 false true %d=3000; Entry 8000 true true %d=2000,%d=2000,%d=2000,%d=2000", me, o, ed, v, me)
	// Opening the link again adds nobody, so estimates keep their version and open edits still save.
	version := func() (v int64) {
		t.Helper()
		if err := pool.QueryRow(ctx, "SELECT version FROM expenses WHERE id=$1", ids[1]).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := version()
	request(editorID, http.MethodPost, "/api/v1/join", memberships.AcceptInput{Token: link.Token}, http.StatusOK, nil)
	if after := version(); after != before {
		t.Fatalf("repeat join bumped the estimate version %d -> %d", before, after)
	}
	request(outsiderID, http.MethodPut, fmt.Sprintf("%s/members/%d", tripPath, viewerID), memberships.RoleInput{Role: memberships.RoleViewer}, http.StatusOK, nil)
	wantCosts("Tickets 3000 false true %d=3000; Entry 6000 true true %d=2000,%d=2000,%d=2000", me, o, ed, me)
	request(outsiderID, http.MethodPost, tripPath+"/transfer-ownership", memberships.TransferInput{UserID: viewerID}, http.StatusNoContent, nil)
	wantCosts("Tickets 3000 false true %d=3000; Entry 8000 true true %d=2000,%d=2000,%d=2000,%d=2000", me, o, ed, v, me)

	// Paying toward an estimate freezes it too.
	request(outsiderID, http.MethodPost, tripPath+"/expense_payments", expenses.TransactionInput{ExpenseID: ids[1], PayerID: outsiderID, Currency: "EUR", Amount: "600", Date: "2027-02-01"}, http.StatusCreated, nil)
	request(viewerID, http.MethodPut, fmt.Sprintf("%s/members/%d", tripPath, editorID), memberships.RoleInput{Role: memberships.RoleViewer}, http.StatusOK, nil)
	wantCosts("Tickets 3000 false true %d=3000; Entry 8000 false true %d=2000,%d=2000,%d=2000,%d=2000", me, o, ed, v, me)

	// A re-split that would push a currency's total past the supported range is refused:
	// two USD 1.5e18-per-person estimates are fine for 3 people, not for 4.
	if _, err := pool.Exec(ctx, `WITH huge AS (
		INSERT INTO expenses (trip_id,created_by_user_id,description,currency,amount_minor,incurred_on,split_mode,idempotency_key,request_hash,amount_basis,estimate)
		SELECT $1,$2,'Huge '||n,'USD',4500000000000000000,'2027-02-01','equal','huge-'||n,sha256(n::text::bytea),'per_person',true FROM generate_series(1,2) n RETURNING id)
		INSERT INTO expense_shares (expense_id,user_id,amount_minor) SELECT huge.id, u, 1500000000000000000 FROM huge, unnest($3::bigint[]) u`,
		costTrip, viewerID, []int64{o, v, me}); err != nil {
		t.Fatal(err)
	}
	request(viewerID, http.MethodPut, fmt.Sprintf("%s/members/%d", tripPath, editorID), memberships.RoleInput{Role: memberships.RoleMember}, http.StatusBadRequest, nil)
	var role string
	var hugeShares int
	if err := pool.QueryRow(ctx, `SELECT (SELECT role FROM trip_members WHERE trip_id=$1 AND user_id=$2),
		(SELECT count(*) FROM expense_shares s JOIN expenses e ON e.id=s.expense_id WHERE e.trip_id=$1 AND e.currency='USD')`, costTrip, editorID).Scan(&role, &hugeShares); err != nil || role != "viewer" || hugeShares != 6 {
		t.Fatalf("refused re-split changed something: role %q, shares %d, %v", role, hugeShares, err)
	}

	// Someone else's private template can't be used.
	if _, err := pool.Exec(ctx, "UPDATE trip_templates SET visibility='private' WHERE id=$1", tpl.ID); err != nil {
		t.Fatal(err)
	}
	request(outsiderID, http.MethodPost, path+"/trips", templates.UseInput{StartDate: "2027-02-01"}, http.StatusNotFound, nil)
	request(editorID, http.MethodDelete, path, nil, http.StatusNoContent, nil)
	request(editorID, http.MethodGet, path, nil, http.StatusNotFound, nil)

	// A template deleted between reading and starting the trip is 404, not 500.
	_, err = templates.NewRepository(pool).CreateTrip(ctx, editorID, templates.NewTrip{
		TemplateID: tpl.ID, Name: "Gone", Destination: "Cebu", TimeZone: trip.TimeZone, StartDate: "2027-01-01", EndDate: "2027-01-01",
	})
	if !errors.Is(err, apperror.ErrNotFound) {
		t.Fatalf("deleted template err = %v", err)
	}
}
