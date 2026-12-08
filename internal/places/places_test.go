package places

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tzf "github.com/ringsaturn/tzf/v2"
	"travel-planner/travel-planner-api/internal/apperror"
)

const sample = `[{"osm_type":"node","osm_id":123,"addresstype":"city","display_name":"Manila, Philippines","lat":"14.5946","lon":"120.9780","namedetails":{"name":"Manila"}}]`

func TestNominatimResponses(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{name: "success", body: sample},
		{name: "empty", body: `[]`},
		{name: "quota", status: 429, want: apperror.ErrUnavailable},
		{name: "malformed", body: `[{"osm_type":"node","osm_id":123}]`, want: apperror.ErrUnavailable},
		{name: "invalid coordinate", body: strings.Replace(sample, `"14.5946"`, `"91"`, 1), want: apperror.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("User-Agent") != userAgent || r.URL.Path != "/search" || r.URL.Query().Get("limit") != "10" {
					t.Errorf("unexpected provider request: %s", r.URL)
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			results, err := NewNominatim(server.URL, &http.Client{Timeout: 5 * time.Second}).Search(context.Background(), "Manila")
			if !errors.Is(err, tc.want) {
				if tc.want != nil || err != nil {
					t.Fatalf("error = %v, want %v", err, tc.want)
				}
			}
			if tc.name == "success" && (len(results) != 1 || results[0].ProviderPlaceID != "N123" || results[0].Kind != "city") {
				t.Fatalf("normalized results: %+v", results)
			}
			if tc.name == "empty" && (results == nil || len(results) != 0) {
				t.Fatalf("empty results: %+v", results)
			}
		})
	}
}

func TestNominatimInterruptedRequests(t *testing.T) {
	for _, scenario := range []string{"canceled", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if scenario == "canceled" {
					cancel() // Cancel only once the provider has received the request.
				}
				<-r.Context().Done()
			}))
			defer provider.Close()
			client := &http.Client{Timeout: 5 * time.Second}
			if scenario == "timeout" {
				client.Timeout = 100 * time.Millisecond
			}
			_, err := NewNominatim(provider.URL, client).Search(ctx, "Manila")
			if !errors.Is(err, apperror.ErrUnavailable) {
				t.Fatalf("%s provider request: %v", scenario, err)
			}
		})
	}
}

func TestDestinationSearch(t *testing.T) {
	store := &memoryStore{places: map[string]Place{}, cache: map[string][]Candidate{}}
	provider := &fakeProvider{candidate: Candidate{ProviderPlaceID: "N123", Kind: "other", Name: "Hotel", Address: "Manila", Latitude: 14.5946, Longitude: 120.978}}
	s := NewService(store, provider, func(float64, float64) string { return "Asia/Manila" })
	results, err := s.Search(context.Background(), 7, "Manila", "destination")
	if err != nil || len(results) != 0 {
		t.Fatalf("non-destination leaked: %+v, %v", results, err)
	}
	if _, cached := store.cache["destinations:manila"]; cached {
		t.Fatal("empty destination search was cached")
	}
	provider.candidate.Kind = "city"
	results, err = s.Search(context.Background(), 7, "Cebu", "destination")
	if err != nil || len(results) != 1 || results[0].TimeZone != "Asia/Manila" {
		t.Fatalf("city search: %+v, %v", results, err)
	}
	provider.candidate.Kind = "region"
	results, err = s.Search(context.Background(), 7, "Siargao", "destination")
	if err != nil || len(results) != 1 || results[0].Kind != "region" {
		t.Fatalf("region search: %+v, %v", results, err)
	}
	provider.candidate.Kind = "country"
	results, err = s.Search(context.Background(), 7, "Philippines", "destination")
	if err != nil || len(results) != 1 || results[0].Kind != "country" {
		t.Fatalf("country search: %+v, %v", results, err)
	}
	provider.results = []Candidate{provider.candidate, provider.candidate}
	provider.results[1].ProviderPlaceID = "W456"
	results, err = s.Search(context.Background(), 7, "duplicate", "destination")
	if err != nil || len(results) != 1 {
		t.Fatalf("duplicate destination: %+v, %v", results, err)
	}
	if _, err := s.Search(context.Background(), 7, "Cebu", "invalid"); !errors.Is(err, apperror.ErrInvalid) {
		t.Fatalf("invalid scope: %v", err)
	}
}

func TestNominatimDestinationTypes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("featureType") {
		case "":
			_, _ = w.Write([]byte(`[{"osm_type":"relation","osm_id":1,"addresstype":"country","display_name":"Philippines","lat":"12","lon":"122"},{"osm_type":"relation","osm_id":4,"addresstype":"island","display_name":"Siargao, Philippines","lat":"9.8","lon":"126.1"}]`))
		case "settlement":
			_, _ = w.Write([]byte(`[{"osm_type":"node","osm_id":2,"addresstype":"town","display_name":"Cebu, Philippines","lat":"10","lon":"123"},{"osm_type":"node","osm_id":3,"addresstype":"hotel","display_name":"Hotel","lat":"10","lon":"123"}]`))
		default:
			t.Error("destination search used an unrelated provider filter")
		}
	}))
	defer server.Close()
	items, err := NewNominatim(server.URL, &http.Client{Timeout: time.Second}).SearchDestinations(context.Background(), "Philippines")
	if err != nil || len(items) != 4 || items[0].Kind != "country" || items[1].Kind != "region" || items[2].Kind != "city" || items[3].Kind != "other" {
		t.Fatalf("destination types: %+v, %v", items, err)
	}
}

type memoryStore struct {
	places  map[string]Place
	cache   map[string][]Candidate
	upserts int
}

func (m *memoryStore) Get(_ context.Context, id int64) (Place, error) {
	for _, place := range m.places {
		if place.ID == id {
			return place, nil
		}
	}
	return Place{}, apperror.ErrNotFound
}
func (m *memoryStore) Upsert(_ context.Context, candidate Candidate) (Place, error) {
	m.upserts++
	place := m.places[candidate.ProviderPlaceID]
	if place.ID == 0 {
		place.ID = int64(len(m.places) + 1)
	}
	place.Provider, place.Candidate, place.RefreshedAt = "osm", candidate, time.Now()
	m.places[candidate.ProviderPlaceID] = place
	return place, nil
}
func (m *memoryStore) CachedSearch(_ context.Context, key string) ([]Candidate, bool, error) {
	items, ok := m.cache[key]
	return items, ok, nil
}
func (m *memoryStore) CacheSearch(_ context.Context, key string, items []Candidate) error {
	m.cache[key] = items
	return nil
}

type fakeProvider struct {
	searches, lookups int
	candidate         Candidate
	results           []Candidate
}

func (f *fakeProvider) Search(context.Context, string) ([]Candidate, error) {
	f.searches++
	if f.results != nil {
		return f.results, nil
	}
	return []Candidate{f.candidate}, nil
}
func (f *fakeProvider) SearchDestinations(ctx context.Context, query string) ([]Candidate, error) {
	return f.Search(ctx, query)
}
func (f *fakeProvider) Lookup(context.Context, string) (Candidate, error) {
	f.lookups++
	return f.candidate, nil
}

func TestSearchCacheResolveAndLimits(t *testing.T) {
	finder, err := tzf.NewEmbeddedFinder()
	if err != nil {
		t.Fatal(err)
	}
	store := &memoryStore{places: map[string]Place{}, cache: map[string][]Candidate{}}
	provider := &fakeProvider{candidate: Candidate{ProviderPlaceID: "N123", Name: "City Hall", Address: "Manila", Latitude: 14.5946, Longitude: 120.978}}
	service := NewService(store, provider, finder.GetTimezoneName)
	for i := 0; i < 10; i++ {
		query := "Manila"
		if i%2 == 1 {
			query = " manila "
		}
		items, err := service.Search(context.Background(), 7, query)
		if err != nil || len(items) != 1 || items[0].TimeZone != "Asia/Manila" {
			t.Fatalf("search: %+v, %v", items, err)
		}
	}
	if provider.searches != 1 {
		t.Fatalf("cache missed: %d provider calls", provider.searches)
	}
	if _, err := service.Search(context.Background(), 7, "Manila"); !errors.Is(err, apperror.ErrRateLimited) {
		t.Fatalf("user limit: %v", err)
	}
	for i := 0; i < 2; i++ {
		place, err := service.Resolve(context.Background(), "N123")
		if err != nil || place.ID != 1 || place.TimeZone != "Asia/Manila" {
			t.Fatalf("resolve: %+v, %v", place, err)
		}
	}
	if provider.lookups != 2 || store.upserts != 2 || len(store.places) != 1 {
		t.Fatal("resolve did not refresh and deduplicate")
	}
	if _, err := service.Resolve(context.Background(), "https://example.com"); !errors.Is(err, apperror.ErrInvalid) {
		t.Fatalf("invalid reference: %v", err)
	}
	provider.candidate.Latitude = 100
	if _, err := service.Resolve(context.Background(), "N123"); !errors.Is(err, apperror.ErrUnavailable) {
		t.Fatalf("invalid coordinates: %v", err)
	}
	provider.candidate.Latitude = 14.5946
	badZone := NewService(store, provider, func(float64, float64) string { return "Unknown/Zone" })
	if _, err := badZone.Resolve(context.Background(), "N123"); !errors.Is(err, apperror.ErrUnavailable) {
		t.Fatalf("invalid time zone: %v", err)
	}
}
