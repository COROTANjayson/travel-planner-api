package templates

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"travel-planner/travel-planner-api/internal/auth"
	"travel-planner/travel-planner-api/internal/httpx"
)

// withID reads the signed-in user and one path ID, answering errors itself.
func withID(name string, next func(w http.ResponseWriter, r *http.Request, userID, id int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, ok := auth.UserID(w, r)
		if !ok {
			return
		}
		id, err := httpx.ID(r, name)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		next(w, r, userID, id)
	}
}

func Register(r chi.Router, s *Service) {
	r.Post("/trips/{tripID}/templates", withID("tripID", func(w http.ResponseWriter, r *http.Request, userID, tripID int64) {
		var in SaveInput
		if err := httpx.Decode(w, r, &in); err != nil {
			httpx.Error(w, err)
			return
		}
		t, err := s.Save(r.Context(), userID, tripID, in)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		w.Header().Set("Location", "/api/v1/templates/"+strconv.FormatInt(t.ID, 10))
		httpx.JSON(w, http.StatusCreated, t)
	}))
	r.Get("/trips/{tripID}/templates/preview", withID("tripID", func(w http.ResponseWriter, r *http.Request, userID, tripID int64) {
		p, err := s.Preview(r.Context(), userID, tripID)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, p)
	}))
	r.Get("/templates", func(w http.ResponseWriter, r *http.Request) {
		userID, ok := auth.UserID(w, r)
		if !ok {
			return
		}
		limit, offset, err := httpx.Pagination(r)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		q := r.URL.Query()
		items, err := s.List(r.Context(), userID, ListFilter{Scope: q.Get("scope"), Q: q.Get("q"), Days: q.Get("days"), Limit: limit, Offset: offset})
		if err != nil {
			httpx.Error(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, items)
	})
	r.Get("/templates/{templateID}", withID("templateID", func(w http.ResponseWriter, r *http.Request, userID, id int64) {
		t, err := s.Get(r.Context(), userID, id)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, t)
	}))
	r.Patch("/templates/{templateID}", withID("templateID", func(w http.ResponseWriter, r *http.Request, userID, id int64) {
		var in SaveInput
		if err := httpx.Decode(w, r, &in); err != nil {
			httpx.Error(w, err)
			return
		}
		t, err := s.Update(r.Context(), userID, id, in)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, t)
	}))
	r.Delete("/templates/{templateID}", withID("templateID", func(w http.ResponseWriter, r *http.Request, userID, id int64) {
		if err := s.Delete(r.Context(), userID, id); err != nil {
			httpx.Error(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	r.Post("/templates/{templateID}/trips", withID("templateID", func(w http.ResponseWriter, r *http.Request, userID, id int64) {
		var in UseInput
		if err := httpx.Decode(w, r, &in); err != nil {
			httpx.Error(w, err)
			return
		}
		tripID, err := s.Use(r.Context(), userID, id, in)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		w.Header().Set("Location", "/api/v1/trips/"+strconv.FormatInt(tripID, 10))
		httpx.JSON(w, http.StatusCreated, map[string]int64{"trip_id": tripID})
	}))
}
