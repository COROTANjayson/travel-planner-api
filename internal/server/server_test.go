package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/auth"
	"travel-planner/travel-planner-api/internal/memberships"
	"travel-planner/travel-planner-api/internal/trips"
)

type failingTrips struct {
	trips.Store
	err error
}

func (s failingTrips) Get(context.Context, int64) (trips.Trip, error) {
	return trips.Trip{}, s.err
}

type allowAuthorizer struct{}

func (allowAuthorizer) RequireParticipant(context.Context, int64, int64) error { return nil }
func (allowAuthorizer) RequireEditor(context.Context, int64, int64) error      { return nil }
func (allowAuthorizer) RequireOwner(context.Context, int64, int64) error       { return nil }

func testIdentity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: 1})))
	})
}

func TestTripsRequireAuthenticatedUserContext(t *testing.T) {
	handler := Router(nil, nil, nil, nil, nil, func(next http.Handler) http.Handler { return next }, nil, nil, nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/trips", nil))
	if w.Code != http.StatusUnauthorized || w.Body.String() != "{\"error\":\"unauthorized\"}\n" {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

func TestHealthAndRequestValidation(t *testing.T) {
	handler := Router(nil, nil, nil, nil, nil, testIdentity, nil, nil, nil)
	for index, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/health", "", 200},
		{"GET", "/unknown", "", 404},
		{"POST", "/health", "", 405},
		{"GET", "/api/v1/trips/not-an-id", "", 400},
		{"GET", "/api/v1/trips/0", "", 400},
		{"GET", "/api/v1/trips?limit=101", "", 400},
		{"GET", "/api/v1/trips?offset=-1", "", 400},
		{"POST", "/api/v1/trips", "{", 400},
		{"POST", "/api/v1/trips", "{\"unknown\":true}", 400},
		{"POST", "/api/v1/trips", "{} {}", 400},
		{"POST", "/api/v1/trips", "null", 400},
		{"POST", "/api/v1/trips", "{\"name\":\"" + strings.Repeat("a", 1<<20) + "\"}", 400},
		{"POST", "/api/v1/trips/1/activities", "{\"starts_at\":\"2026-10-01T09:00:00\"}", 400},
	} {
		t.Run(fmt.Sprintf("%d %s %s", index, tc.method, tc.path), func(t *testing.T) {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
			if w.Code != tc.status {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
			if !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
				t.Fatal("response is not JSON")
			}
			if tc.path == "/health" && tc.method == "GET" && w.Body.String() != "{\"status\":\"ok\"}\n" {
				t.Fatal(w.Body.String())
			}
		})
	}
}

func TestRepositoryErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{apperror.ErrNotFound, http.StatusNotFound},
		{errors.New("secret database detail"), http.StatusInternalServerError},
	} {
		handler := Router(trips.NewService(failingTrips{err: tc.err}, allowAuthorizer{}), nil, nil, nil, nil, testIdentity, nil, nil, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/trips/1", nil))
		if w.Code != tc.status {
			t.Fatalf("status %d", w.Code)
		}
		if strings.Contains(w.Body.String(), "secret") {
			t.Fatal("database detail leaked")
		}
	}
}

// Building the router with a real membership service mounts the public join route;
// chi panics at startup if that is wired in the wrong order.
func TestJoinPreviewIsPublicAndEverythingElseIsNot(t *testing.T) {
	reject := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	}
	handler := Router(nil, nil, memberships.NewService(nil), nil, nil, reject, nil, nil, nil)
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		// A malformed code is a plain 404 from the service; no sign-in is asked for.
		{http.MethodPost, "/api/v1/join/preview", `{"token":"short"}`, http.StatusNotFound},
		{http.MethodPost, "/api/v1/join", `{"token":"short"}`, http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/trips/1/join-link", "", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/invitations", "", http.StatusUnauthorized},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		if w.Code != tc.want {
			t.Fatalf("%s %s: got %d, want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
}
