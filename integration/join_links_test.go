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
	"travel-planner/travel-planner-api/internal/itinerary"
	"travel-planner/travel-planner-api/internal/memberships"
	"travel-planner/travel-planner-api/internal/server"
	"travel-planner/travel-planner-api/internal/trips"
)

func TestJoinLinks(t *testing.T) {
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

	prefix := fmt.Sprintf("joinlink|%d", time.Now().UnixNano())
	users := make(map[int64]auth.User)
	addUser := func(name, email string, verified bool) int64 {
		t.Helper()
		var user auth.User
		if err := pool.QueryRow(ctx, `INSERT INTO users (auth_subject,email,email_verified,display_name)
			VALUES ($1,$2,$3,$4) RETURNING id,email,email_verified,display_name,created_at,updated_at`,
			prefix+"|"+name, email, verified, name).Scan(&user.ID, &user.Email, &user.EmailVerified, &user.DisplayName, &user.CreatedAt, &user.UpdatedAt); err != nil {
			t.Fatal(err)
		}
		users[user.ID] = user
		return user.ID
	}
	ownerID := addUser("owner", "owner-join@example.com", true)
	editorID := addUser("editor", "editor-join@example.com", true)
	memberID := addUser("member", "member-join@example.com", true)
	strangerID := addUser("stranger", "stranger-join@example.com", true)
	joinerID := addUser("joiner", "joiner-join@example.com", true)
	viewerJoinerID := addUser("viewer-joiner", "viewer-joiner@example.com", true)
	unverifiedID := addUser("unverified", "unverified-join@example.com", false)

	t.Cleanup(func() {
		cleanupPool, err := database.Open(context.Background(), url)
		if err != nil {
			t.Error(err)
			return
		}
		defer cleanupPool.Close()
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := cleanupPool.Exec(cleanupCtx, "DELETE FROM trips WHERE owner_user_id IN (SELECT id FROM users WHERE auth_subject LIKE $1)", prefix+"|%"); err != nil {
			t.Error(err)
			return
		}
		if _, err := cleanupPool.Exec(cleanupCtx, "DELETE FROM users WHERE auth_subject LIKE $1", prefix+"|%"); err != nil {
			t.Error(err)
		}
	})

	testAuth := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, err := strconv.ParseInt(r.Header.Get("X-Test-User-ID"), 10, 64)
			user, ok := users[id]
			if err != nil || !ok {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), user)))
		})
	}
	membershipService := memberships.NewService(memberships.NewRepository(pool)).WithJoinLinkSecret([]byte("integration-test-secret-0123456789"))
	handler := server.Router(
		trips.NewService(trips.NewRepository(pool), membershipService),
		itinerary.NewService(itinerary.NewRepository(pool), membershipService),
		membershipService, nil, nil, testAuth, nil, nil, nil,
	)
	// userID 0 sends no identity at all.
	request := func(userID int64, method, path string, body any, want int, target any) *httptest.ResponseRecorder {
		t.Helper()
		var payload []byte
		if body != nil {
			payload, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewReader(payload)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		if userID != 0 {
			req.Header.Set("X-Test-User-ID", strconv.FormatInt(userID, 10))
		}
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%d %s %s: got %d, want %d: %s", userID, method, path, w.Code, want, w.Body.String())
		}
		if target != nil {
			if err := json.Unmarshal(w.Body.Bytes(), target); err != nil {
				t.Fatal(err)
			}
		}
		return w
	}

	placeID := destinationFixture(t, ctx, pool, url)
	start := time.Date(2026, 9, 30, 16, 0, 0, 0, time.UTC)
	end := time.Date(2026, 10, 3, 15, 59, 59, 0, time.UTC)
	var trip trips.Trip
	request(ownerID, http.MethodPost, "/api/v1/trips", trips.Input{Name: "Join link trip", DestinationPlaceID: &placeID, StartsAt: &start, EndsAt: &end}, http.StatusCreated, &trip)
	base := fmt.Sprintf("/api/v1/trips/%d", trip.ID)
	for id, role := range map[int64]memberships.Role{editorID: memberships.RoleEditor, memberID: memberships.RoleMember} {
		if _, err := pool.Exec(ctx, "INSERT INTO trip_members (trip_id,user_id,role) VALUES ($1,$2,$3)", trip.ID, id, role); err != nil {
			t.Fatal(err)
		}
	}

	// Only the owner manages codes; strangers cannot tell the trip exists.
	body := memberships.JoinLinkInput{Role: memberships.RoleMember}
	request(ownerID, http.MethodGet, base+"/join-link", nil, http.StatusNotFound, nil)
	request(editorID, http.MethodPost, base+"/join-link", body, http.StatusForbidden, nil)
	request(memberID, http.MethodGet, base+"/join-link", nil, http.StatusForbidden, nil)
	request(strangerID, http.MethodPost, base+"/join-link", body, http.StatusNotFound, nil)
	request(ownerID, http.MethodPost, base+"/join-link", memberships.JoinLinkInput{Role: "owner"}, http.StatusBadRequest, nil)

	var link, again memberships.JoinLink
	request(ownerID, http.MethodPost, base+"/join-link", body, http.StatusCreated, &link)
	if len(link.Token) != 43 || link.Role != memberships.RoleMember || time.Until(link.ExpiresAt) < 6*24*time.Hour {
		t.Fatalf("unexpected link: %+v", link)
	}
	request(ownerID, http.MethodGet, base+"/join-link", nil, http.StatusOK, &again)
	if again.Token != link.Token {
		t.Fatal("reading the link must return the same code")
	}

	// The preview needs no sign-in and exposes no emails.
	var preview memberships.JoinPreview
	w := request(0, http.MethodPost, "/api/v1/join/preview", memberships.AcceptInput{Token: link.Token}, http.StatusOK, &preview)
	if preview.TripID != trip.ID || preview.TripName != "Join link trip" || preview.InviterName != "owner" || preview.TravelerCount != 3 || preview.Role != memberships.RoleMember {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if strings.Contains(w.Body.String(), "@") {
		t.Fatalf("preview leaked an email: %s", w.Body.String())
	}
	if preview.TimeZone == "" {
		t.Fatalf("preview must carry the trip's time zone: %+v", preview)
	}
	// The table holds a hash and a nonce, never the code: a copy of it opens no trip.
	var leaked int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM trip_join_links l WHERE l::text LIKE '%' || $1 || '%'", link.Token).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("join code found in trip_join_links (rows=%d, err=%v)", leaked, err)
	}
	request(0, http.MethodPost, "/api/v1/join/preview", memberships.AcceptInput{Token: strings.Repeat("a", 43)}, http.StatusNotFound, nil)
	request(0, http.MethodPost, "/api/v1/join", memberships.AcceptInput{Token: link.Token}, http.StatusUnauthorized, nil)

	// Joining needs a verified email; a pending email invitation for the joiner is closed by it.
	request(unverifiedID, http.MethodPost, "/api/v1/join", memberships.AcceptInput{Token: link.Token}, http.StatusForbidden, nil)
	request(ownerID, http.MethodPost, base+"/invitations", memberships.InvitationInput{Email: "joiner-join@example.com", Role: memberships.RoleViewer}, http.StatusCreated, nil)
	var joined memberships.Participant
	request(joinerID, http.MethodPost, "/api/v1/join", memberships.AcceptInput{Token: link.Token}, http.StatusOK, &joined)
	if joined.UserID != joinerID || joined.Role != memberships.RoleMember {
		t.Fatalf("unexpected participant: %+v", joined)
	}
	var pending []memberships.Invitation
	request(ownerID, http.MethodGet, base+"/invitations?status=pending", nil, http.StatusOK, &pending)
	if len(pending) != 0 {
		t.Fatalf("pending invitation should be closed by joining: %+v", pending)
	}
	// Repeating, or an owner or existing member opening the code, changes nothing.
	request(joinerID, http.MethodPost, "/api/v1/join", memberships.AcceptInput{Token: link.Token}, http.StatusOK, &joined)
	var asOwner, asEditor memberships.Participant
	request(ownerID, http.MethodPost, "/api/v1/join", memberships.AcceptInput{Token: link.Token}, http.StatusOK, &asOwner)
	request(editorID, http.MethodPost, "/api/v1/join", memberships.AcceptInput{Token: link.Token}, http.StatusOK, &asEditor)
	if asOwner.Role != memberships.RoleOwner || asEditor.Role != memberships.RoleEditor {
		t.Fatalf("existing roles must survive: %+v %+v", asOwner, asEditor)
	}
	var members []memberships.Participant
	request(ownerID, http.MethodGet, base+"/members", nil, http.StatusOK, &members)
	if len(members) != 4 {
		t.Fatalf("want owner, editor, member and joiner, got %+v", members)
	}

	// Changing the role keeps the code; later joiners get the new role.
	var updated memberships.JoinLink
	request(ownerID, http.MethodPatch, base+"/join-link", memberships.JoinLinkInput{Role: memberships.RoleViewer}, http.StatusOK, &updated)
	if updated.Token != link.Token || updated.Role != memberships.RoleViewer {
		t.Fatalf("role change must keep the token: %+v", updated)
	}
	request(viewerJoinerID, http.MethodPost, "/api/v1/join", memberships.AcceptInput{Token: link.Token}, http.StatusOK, &joined)
	if joined.Role != memberships.RoleViewer {
		t.Fatalf("want viewer, got %+v", joined)
	}

	// Reset kills the old code.
	var fresh memberships.JoinLink
	request(ownerID, http.MethodPost, base+"/join-link", body, http.StatusCreated, &fresh)
	if fresh.Token == link.Token {
		t.Fatal("reset must issue a new code")
	}
	request(0, http.MethodPost, "/api/v1/join/preview", memberships.AcceptInput{Token: link.Token}, http.StatusNotFound, nil)
	request(strangerID, http.MethodPost, "/api/v1/join", memberships.AcceptInput{Token: link.Token}, http.StatusNotFound, nil)

	// An expired code is dead, and the owner can make a new one over it.
	if _, err := pool.Exec(ctx, "UPDATE trip_join_links SET expires_at=now()-interval '1 minute' WHERE trip_id=$1 AND revoked_at IS NULL", trip.ID); err != nil {
		t.Fatal(err)
	}
	request(0, http.MethodPost, "/api/v1/join/preview", memberships.AcceptInput{Token: fresh.Token}, http.StatusNotFound, nil)
	request(strangerID, http.MethodPost, "/api/v1/join", memberships.AcceptInput{Token: fresh.Token}, http.StatusNotFound, nil)
	request(ownerID, http.MethodGet, base+"/join-link", nil, http.StatusNotFound, nil)
	request(ownerID, http.MethodPatch, base+"/join-link", body, http.StatusNotFound, nil)
	request(ownerID, http.MethodPost, base+"/join-link", body, http.StatusCreated, &fresh)
}
