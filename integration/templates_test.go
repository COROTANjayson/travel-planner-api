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

	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/auth"
	"travel-planner/travel-planner-api/internal/database"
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
	authz := memberships.NewService(memberships.NewRepository(pool))
	handler := server.Router(
		trips.NewService(trips.NewRepository(pool), authz),
		itinerary.NewService(itinerary.NewRepository(pool), authz),
		authz, nil,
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
	date := "2026-10-01"
	request(ownerID, http.MethodPost, fmt.Sprintf("/api/v1/trips/%d/prep-tasks", trip.ID), prep.CreateInput{
		Title: "Buy tickets", Kind: prep.KindOnePerson, AssigneeUserID: &editorID, ActivityID: &activity.ID, Date: &date,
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

	save := fmt.Sprintf("/api/v1/trips/%d/templates", trip.ID)
	request(viewerID, http.MethodPost, save, templates.SaveInput{Name: "No"}, http.StatusForbidden, nil)
	request(outsiderID, http.MethodPost, save, templates.SaveInput{Name: "No"}, http.StatusNotFound, nil)
	var tpl templates.Template
	request(editorID, http.MethodPost, save, templates.SaveInput{Name: " Weekend ", Description: "Three days"}, http.StatusCreated, &tpl)
	c := tpl.Content
	if tpl.Name != "Weekend" || tpl.DayCount != 3 || tpl.GroupSize != 2 || tpl.Visibility != "private" || tpl.AuthorUserID != editorID {
		t.Fatalf("template = %+v", tpl)
	}
	if len(c.Activities) != 1 || c.Activities[0].Day != 2 || c.Activities[0].StartTime != "09:00" || c.Activities[0].DurationMinutes != 90 || c.Activities[0].Checklist[0] != "tickets" {
		t.Fatalf("activities = %+v", c.Activities)
	}
	if len(c.Prep) != 1 || *c.Prep[0].DayOffset != 0 || *c.Prep[0].ActivityRef != 0 {
		t.Fatalf("prep = %+v", c.Prep)
	}
	if len(c.Costs) != 1 || c.Costs[0].Description != "Tickets" || c.Costs[0].Amount != "3000" {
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
	request(editorID, http.MethodPatch, path, templates.SaveInput{Name: "Renamed"}, http.StatusOK, &tpl)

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
	if len(tasks) != 1 || tasks[0].Assignee != nil || *tasks[0].Date != "2027-01-01" || tasks[0].Activity == nil || tasks[0].Activity.ID != activities[0].ID {
		t.Fatalf("new prep = %+v", tasks)
	}
	var expenseCount int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM expenses WHERE trip_id=$1", newTrip).Scan(&expenseCount); err != nil || expenseCount != 0 {
		t.Fatalf("new trip expenses = %d, %v", expenseCount, err)
	}
	request(editorID, http.MethodPost, path+"/trips", templates.UseInput{StartDate: "Jan 1"}, http.StatusBadRequest, nil)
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
