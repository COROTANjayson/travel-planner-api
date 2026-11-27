package expenses

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"travel-planner/travel-planner-api/internal/httpx"
)

func registerPersonal(r chi.Router, s *Service) {
	r.Route("/trips/{tripID}/personal-expenses", func(r chi.Router) {
		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			actor, trip, ok := requestIDs(w, r)
			if !ok {
				return
			}
			limit, offset, err := httpx.Pagination(r)
			if err != nil {
				httpx.Error(w, err)
				return
			}
			result, err := s.listPersonal(r.Context(), actor, trip, r.URL.Query().Get("currency"), limit, offset)
			if err != nil {
				httpx.Error(w, err)
				return
			}
			httpx.JSON(w, 200, result)
		})
		r.Get("/{recordID}", func(w http.ResponseWriter, r *http.Request) {
			actor, trip, id, ok := personalIDs(w, r)
			if !ok {
				return
			}
			result, err := s.getPersonal(r.Context(), actor, trip, id)
			if err != nil {
				httpx.Error(w, err)
				return
			}
			httpx.JSON(w, 200, result)
		})
		r.Post("/", func(w http.ResponseWriter, r *http.Request) {
			if actor, trip, ok := requestIDs(w, r); ok {
				writePersonal(w, r, s, actor, trip, 0)
			}
		})
		r.Put("/{recordID}", func(w http.ResponseWriter, r *http.Request) {
			if actor, trip, id, ok := personalIDs(w, r); ok {
				writePersonal(w, r, s, actor, trip, id)
			}
		})
		r.Delete("/{recordID}", func(w http.ResponseWriter, r *http.Request) {
			actor, trip, id, ok := personalIDs(w, r)
			if !ok {
				return
			}
			version, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
			if err != nil {
				httpx.Error(w, invalid("positive version is required"))
				return
			}
			if err := s.removePersonal(r.Context(), actor, trip, id, version); err != nil {
				httpx.Error(w, err)
				return
			}
			w.WriteHeader(204)
		})
	})
}

func personalIDs(w http.ResponseWriter, r *http.Request) (int64, int64, int64, bool) {
	actor, trip, ok := requestIDs(w, r)
	if !ok {
		return 0, 0, 0, false
	}
	id, err := httpx.ID(r, "recordID")
	if err != nil {
		httpx.Error(w, err)
		return 0, 0, 0, false
	}
	return actor, trip, id, true
}

func writePersonal(w http.ResponseWriter, r *http.Request, s *Service, actor, trip, id int64) {
	var in PersonalInput
	if err := httpx.Decode(w, r, &in); err != nil {
		httpx.Error(w, err)
		return
	}
	result, created, err := s.savePersonal(r.Context(), actor, trip, id, in, r.Header.Get("Idempotency-Key"))
	if err != nil {
		httpx.Error(w, err)
		return
	}
	status := 200
	if created {
		status = 201
		w.Header().Set("Location", fmt.Sprintf("/api/v1/trips/%d/personal-expenses/%d", trip, result.ID))
	}
	httpx.JSON(w, status, result)
}
