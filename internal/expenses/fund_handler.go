package expenses

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"travel-planner/travel-planner-api/internal/httpx"
)

func registerFund(r chi.Router, s *Service) {
	r.Route("/trips/{tripID}/fund", func(r chi.Router) {
		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			actor, trip, ok := requestIDs(w, r)
			if !ok {
				return
			}
			result, err := s.fund(r.Context(), actor, trip)
			if err != nil {
				httpx.Error(w, err)
				return
			}
			httpx.JSON(w, 200, result)
		})
		r.Post("/contributions", func(w http.ResponseWriter, r *http.Request) {
			if actor, trip, ok := requestIDs(w, r); ok {
				writeFundMoney(w, r, s, actor, trip, 0)
			}
		})
		r.Put("/contributions/{recordID}", func(w http.ResponseWriter, r *http.Request) {
			if actor, trip, id, ok := personalIDs(w, r); ok {
				writeFundMoney(w, r, s, actor, trip, id)
			}
		})
		r.Delete("/contributions/{recordID}", func(w http.ResponseWriter, r *http.Request) {
			actor, trip, id, ok := personalIDs(w, r)
			if !ok {
				return
			}
			version, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
			if err != nil {
				httpx.Error(w, invalid("positive version is required"))
				return
			}
			if err := s.removeFundMoney(r.Context(), actor, trip, id, version); err != nil {
				httpx.Error(w, err)
				return
			}
			w.WriteHeader(204)
		})
		r.Post("/returns", func(w http.ResponseWriter, r *http.Request) {
			actor, trip, ok := requestIDs(w, r)
			if !ok {
				return
			}
			var in FundReturnInput
			if err := httpx.Decode(w, r, &in); err != nil {
				httpx.Error(w, err)
				return
			}
			result, err := s.returnFundMoney(r.Context(), actor, trip, in, r.Header.Get("Idempotency-Key"))
			if err != nil {
				httpx.Error(w, err)
				return
			}
			httpx.JSON(w, 200, result)
		})
	})
}

func writeFundMoney(w http.ResponseWriter, r *http.Request, s *Service, actor, trip, id int64) {
	var in FundInput
	if err := httpx.Decode(w, r, &in); err != nil {
		httpx.Error(w, err)
		return
	}
	result, created, err := s.saveFundMoney(r.Context(), actor, trip, id, in, r.Header.Get("Idempotency-Key"))
	if err != nil {
		httpx.Error(w, err)
		return
	}
	status := 200
	if created {
		status = 201
	}
	httpx.JSON(w, status, result)
}
