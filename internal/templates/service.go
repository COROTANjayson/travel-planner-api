package templates

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode/utf8"

	"travel-planner/travel-planner-api/internal/apperror"
)

type Store interface {
	Source(ctx context.Context, actor, tripID int64) (Source, error)
	Create(ctx context.Context, actor int64, t Template) (Template, error)
	List(ctx context.Context, actor int64, limit, offset int) ([]Template, error)
	Get(ctx context.Context, actor, id int64) (Template, error)
	Update(ctx context.Context, actor, id int64, in SaveInput) (Template, error)
	Delete(ctx context.Context, actor, id int64) error
	CreateTrip(ctx context.Context, actor int64, trip NewTrip) (int64, error)
}

type Service struct{ store Store }

func NewService(store Store) *Service { return &Service{store: store} }

func validate(in SaveInput) (SaveInput, error) {
	in.Name, in.Description = strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)
	// Bytes, not characters: the name becomes a trip name, which the database caps at 200 bytes.
	if in.Name == "" || len(in.Name) > 200 {
		return in, fmt.Errorf("%w: template name is required and can be up to 200 bytes (fewer characters for non-Latin scripts)", apperror.ErrInvalid)
	}
	if utf8.RuneCountInString(in.Description) > 500 {
		return in, fmt.Errorf("%w: description can be up to 500 characters", apperror.ErrInvalid)
	}
	return in, nil
}

// Save copies a trip the actor can edit into a new private template.
func (s *Service) Save(ctx context.Context, actor, tripID int64, in SaveInput) (Template, error) {
	in, err := validate(in)
	if err != nil {
		return Template{}, err
	}
	src, err := s.store.Source(ctx, actor, tripID)
	if err != nil {
		return Template{}, err
	}
	content, dayCount, err := snapshot(src)
	if err != nil {
		return Template{}, err
	}
	return s.store.Create(ctx, actor, Template{
		SourceTripID: &src.TripID, Name: in.Name, Description: in.Description,
		Destination: src.Destination, DestinationPlaceID: src.DestinationPlaceID, TimeZone: src.TimeZone,
		DayCount: dayCount, GroupSize: max(src.GroupSize, 1), Visibility: "private", Content: &content,
	})
}

func (s *Service) List(ctx context.Context, actor int64, limit, offset int) ([]Template, error) {
	return s.store.List(ctx, actor, limit, offset)
}
func (s *Service) Get(ctx context.Context, actor, id int64) (Template, error) {
	return s.store.Get(ctx, actor, id)
}
func (s *Service) Update(ctx context.Context, actor, id int64, in SaveInput) (Template, error) {
	in, err := validate(in)
	if err != nil {
		return Template{}, err
	}
	return s.store.Update(ctx, actor, id, in)
}
func (s *Service) Delete(ctx context.Context, actor, id int64) error {
	return s.store.Delete(ctx, actor, id)
}

// Use starts a new trip, owned by the actor, from one of their templates.
func (s *Service) Use(ctx context.Context, actor, id int64, in UseInput) (int64, error) {
	t, err := s.store.Get(ctx, actor, id)
	if err != nil {
		return 0, err
	}
	trip, err := layOut(t, in.StartDate)
	if err != nil {
		return 0, err
	}
	return s.store.CreateTrip(ctx, actor, trip)
}

func parseDate(value string) (time.Time, error) {
	d, err := time.Parse(time.DateOnly, value)
	if err != nil || d.Year() < 1 || d.Year() > 9999 {
		return d, fmt.Errorf("%w: dates must be YYYY-MM-DD", apperror.ErrInvalid)
	}
	return d, nil
}

func daysBetween(from, to time.Time) int { return int(math.Round(to.Sub(from).Hours() / 24)) }

// snapshot turns a trip into relative days and drops everything about people.
func snapshot(src Source) (Content, int, error) {
	zone, err := time.LoadLocation(src.TimeZone)
	if err != nil {
		return Content{}, 0, err
	}
	start, err := parseDate(src.StartDate)
	if err != nil {
		return Content{}, 0, err
	}
	end, err := parseDate(src.EndDate)
	if err != nil {
		return Content{}, 0, err
	}
	content := Content{Activities: []Activity{}, Prep: []Prep{}, Costs: []Cost{}}
	activityRefs, prepRefs := map[int64]int{}, map[int64]int{}
	for _, a := range src.Activities {
		local := a.StartsAt.In(zone)
		day := daysBetween(start, time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)) + 1
		checklist := a.Checklist
		if checklist == nil {
			checklist = []string{}
		}
		activityRefs[a.ID] = len(content.Activities)
		content.Activities = append(content.Activities, Activity{
			Ref: len(content.Activities), Title: a.Title, Category: a.Category, Day: day,
			StartTime: local.Format("15:04"), DurationMinutes: int(math.Ceil(a.EndsAt.Sub(a.StartsAt).Minutes())),
			Place: a.Place, Checklist: checklist,
		})
	}
	for _, p := range src.Prep {
		item := Prep{Ref: len(content.Prep), Title: p.Title, Kind: p.Kind}
		if p.ActivityID != nil {
			if ref, ok := activityRefs[*p.ActivityID]; ok {
				item.ActivityRef = &ref
			}
		}
		if p.Date != nil {
			d, err := parseDate(*p.Date)
			if err != nil {
				return Content{}, 0, err
			}
			offset := daysBetween(start, d)
			item.DayOffset = &offset
		}
		prepRefs[p.ID] = item.Ref
		content.Prep = append(content.Prep, item)
	}
	for _, c := range src.Costs {
		cost := Cost{Description: c.Description, Currency: c.Currency, Amount: c.Amount, Basis: c.Basis}
		if c.ActivityID != nil {
			if ref, ok := activityRefs[*c.ActivityID]; ok {
				cost.ActivityRef = &ref
			}
		}
		if c.PrepTaskID != nil {
			if ref, ok := prepRefs[*c.PrepTaskID]; ok {
				cost.PrepRef = &ref
			}
		}
		if cost.ActivityRef != nil || cost.PrepRef != nil {
			content.Costs = append(content.Costs, cost)
		}
	}
	return content, daysBetween(start, end) + 1, nil
}

// layOut places a template on real dates starting at startDate, at the same
// local times in the template's time zone.
func layOut(t Template, startDate string) (NewTrip, error) {
	start, err := parseDate(startDate)
	if err != nil {
		return NewTrip{}, err
	}
	end := start.AddDate(0, 0, t.DayCount-1)
	if end.Year() > 9999 {
		return NewTrip{}, fmt.Errorf("%w: the trip would end after year 9999", apperror.ErrInvalid)
	}
	zone, err := time.LoadLocation(t.TimeZone)
	if err != nil {
		return NewTrip{}, err
	}
	trip := NewTrip{
		TemplateID: t.ID, Name: t.Name, Destination: t.Destination, DestinationPlaceID: t.DestinationPlaceID,
		TimeZone: t.TimeZone, StartDate: start.Format(time.DateOnly), EndDate: end.Format(time.DateOnly),
	}
	if t.Content == nil {
		return trip, nil
	}
	for _, a := range t.Content.Activities {
		clock, err := time.Parse("15:04", a.StartTime)
		if err != nil {
			return NewTrip{}, err
		}
		day := start.AddDate(0, 0, a.Day-1)
		startsAt := time.Date(day.Year(), day.Month(), day.Day(), clock.Hour(), clock.Minute(), 0, 0, zone).UTC()
		activity := NewActivity{Title: a.Title, Category: a.Category, StartsAt: startsAt,
			EndsAt: startsAt.Add(time.Duration(a.DurationMinutes) * time.Minute), Checklist: a.Checklist}
		if a.Place != nil {
			activity.PlaceID = &a.Place.ID
		}
		trip.Activities = append(trip.Activities, activity)
	}
	for _, p := range t.Content.Prep {
		item := NewPrep{Title: p.Title, Kind: p.Kind, ActivityRef: p.ActivityRef}
		if p.DayOffset != nil {
			date := start.AddDate(0, 0, *p.DayOffset).Format(time.DateOnly)
			item.Date = &date
		}
		trip.Prep = append(trip.Prep, item)
	}
	return trip, nil
}
