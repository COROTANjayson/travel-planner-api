package templates

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode/utf8"

	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/memberships"
)

type Store interface {
	Source(ctx context.Context, actor, tripID int64) (Source, error)
	Create(ctx context.Context, actor int64, t Template) (Template, error)
	List(ctx context.Context, actor int64, f ListFilter) ([]Template, error)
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
	if in.Visibility != "" && in.Visibility != "private" && in.Visibility != "public" {
		return in, fmt.Errorf("%w: visibility must be private or public", apperror.ErrInvalid)
	}
	if in.Keep != nil && in.Fingerprint == "" {
		return in, fmt.Errorf("%w: keep needs the fingerprint of the reviewed preview", apperror.ErrInvalid)
	}
	if in.Cover != "" && !slices.Contains(Covers, in.Cover) {
		return in, fmt.Errorf("%w: cover must be one of %s", apperror.ErrInvalid, strings.Join(Covers, ", "))
	}
	return in, nil
}

// maxDays matches the day_count check in migration 00027.
const maxDays = 3660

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
	visibility := "private"
	if in.Visibility == "public" {
		if src.Role != memberships.RoleOwner {
			return Template{}, fmt.Errorf("%w: only the trip's owner can share it with everyone", apperror.ErrForbidden)
		}
		visibility = "public"
	}
	if in.Keep != nil {
		seen, err := preview(src)
		if err != nil {
			return Template{}, err
		}
		if seen.Fingerprint != in.Fingerprint {
			return Template{}, fmt.Errorf("%w: the trip changed while you were checking it; check it again", apperror.ErrConflict)
		}
	}
	content, dayCount, err := snapshot(keepOnly(src, in.Keep))
	if err != nil {
		return Template{}, err
	}
	if dayCount > maxDays {
		return Template{}, fmt.Errorf("%w: a template can be up to %d days long", apperror.ErrInvalid, maxDays)
	}
	content.clearIDs()
	return finish(actor)(s.store.Create(ctx, actor, Template{
		SourceTripID: &src.TripID, Name: in.Name, Description: in.Description,
		Destination: src.Destination, DestinationPlaceID: src.DestinationPlaceID, TimeZone: src.TimeZone,
		DayCount: dayCount, GroupSize: max(src.GroupSize, 1), Visibility: visibility, Cover: cover(in.Cover), Content: &content,
	}))
}

// Preview shows what saving the trip would keep, so the owner can leave items out.
func (s *Service) Preview(ctx context.Context, actor, tripID int64) (Preview, error) {
	src, err := s.store.Source(ctx, actor, tripID)
	if err != nil {
		return Preview{}, err
	}
	return preview(src)
}

// preview is the whole trip as a template would keep it, fingerprinted so a save
// can tell whether the owner reviewed exactly this.
func preview(src Source) (Preview, error) {
	content, dayCount, err := snapshot(src)
	if err != nil {
		return Preview{}, err
	}
	p := Preview{TimeZone: src.TimeZone, DayCount: dayCount, GroupSize: max(src.GroupSize, 1), Content: content}
	// Places are shared: anyone picking one bumps its timestamps, which aren't this trip changing.
	hashed := p
	hashed.Content.Activities = slices.Clone(content.Activities)
	for i, a := range hashed.Content.Activities {
		if a.Place != nil {
			place := *a.Place
			place.RefreshedAt, place.CreatedAt, place.UpdatedAt = time.Time{}, time.Time{}, time.Time{}
			hashed.Content.Activities[i].Place = &place
		}
	}
	body, err := json.Marshal(hashed)
	if err != nil {
		return Preview{}, err
	}
	sum := sha256.Sum256(body)
	p.Fingerprint = hex.EncodeToString(sum[:])
	return p, nil
}

// keepOnly keeps the named items and nothing else. A cost needs its activity
// or prep task kept too; prep tied to a dropped activity stays, unlinked.
func keepOnly(src Source, keep *Keep) Source {
	if keep == nil {
		return src
	}
	out := src
	out.Activities, out.Prep, out.Costs = nil, nil, nil
	for _, a := range src.Activities {
		if !slices.Contains(keep.ActivityIDs, a.ID) {
			continue
		}
		kept := []string{}
		for _, item := range a.Checklist {
			if slices.Contains(keep.Checklist[a.ID], item) {
				kept = append(kept, item)
			}
		}
		a.Checklist = kept
		out.Activities = append(out.Activities, a)
	}
	for _, p := range src.Prep {
		if slices.Contains(keep.PrepIDs, p.ID) {
			out.Prep = append(out.Prep, p)
		}
	}
	for _, c := range src.Costs {
		if slices.Contains(keep.ExpenseIDs, c.ID) &&
			(c.ActivityID == nil || slices.Contains(keep.ActivityIDs, *c.ActivityID)) &&
			(c.PrepTaskID == nil || slices.Contains(keep.PrepIDs, *c.PrepTaskID)) {
			out.Costs = append(out.Costs, c)
		}
	}
	return out
}

func (c *Content) clearIDs() {
	for i := range c.Activities {
		c.Activities[i].ID = 0
	}
	for i := range c.Prep {
		c.Prep[i].ID = 0
	}
	for i := range c.Costs {
		c.Costs[i].ID = 0
	}
}

// finish adds the fields that depend on who is asking or on the content.
func finish(actor int64) func(Template, error) (Template, error) {
	return func(t Template, err error) (Template, error) {
		if err != nil {
			return t, err
		}
		t.IsMine = t.AuthorUserID == actor
		t.CostEach = []Money{}
		if t.Content != nil {
			t.CostEach, err = costEach(t.Content.Costs, t.GroupSize)
		}
		return t, err
	}
}

func (s *Service) List(ctx context.Context, actor int64, f ListFilter) ([]Template, error) {
	f.Q = strings.TrimSpace(f.Q)
	if f.Scope == "" {
		f.Scope = "mine"
	}
	if f.Scope != "mine" && f.Scope != "discover" {
		return nil, fmt.Errorf("%w: scope must be mine or discover", apperror.ErrInvalid)
	}
	if f.Days != "" && f.Days != "short" && f.Days != "medium" && f.Days != "long" {
		return nil, fmt.Errorf("%w: days must be short, medium or long", apperror.ErrInvalid)
	}
	if utf8.RuneCountInString(f.Q) > 200 {
		return nil, fmt.Errorf("%w: search can be up to 200 characters", apperror.ErrInvalid)
	}
	items, err := s.store.List(ctx, actor, f)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if items[i], err = finish(actor)(items[i], nil); err != nil {
			return nil, err
		}
		items[i].Content = nil // lists stay light; the detail page loads content
	}
	return items, nil
}
func (s *Service) Get(ctx context.Context, actor, id int64) (Template, error) {
	return finish(actor)(s.store.Get(ctx, actor, id))
}
func cover(key string) *string {
	if key == "" {
		return nil
	}
	return &key
}

func (s *Service) Update(ctx context.Context, actor, id int64, in SaveInput) (Template, error) {
	in, err := validate(in)
	if err != nil {
		return Template{}, err
	}
	if in.Keep != nil {
		return Template{}, fmt.Errorf("%w: keep applies only when saving from a trip", apperror.ErrInvalid)
	}
	if in.Visibility == "public" {
		// Sharing goes through saving from the trip, where the owner checks what people will see.
		current, err := s.store.Get(ctx, actor, id)
		if err != nil {
			return Template{}, err
		}
		if current.AuthorUserID != actor {
			return Template{}, apperror.ErrNotFound
		}
		if current.Visibility != "public" {
			return Template{}, fmt.Errorf("%w: share a template by saving it from its trip", apperror.ErrConflict)
		}
	}
	return finish(actor)(s.store.Update(ctx, actor, id, in))
}

// costEach is one person's share per currency, in first-seen order. Group costs
// are summed, then divided by the group size to the nearest minor unit, so
// remainders don't vanish one cost at a time.
func costEach(costs []Cost, groupSize int) ([]Money, error) {
	each, group, order := map[string]int64{}, map[string]int64{}, []string{}
	for _, c := range costs {
		amount, err := strconv.ParseInt(c.Amount, 10, 64)
		if err != nil {
			return nil, err
		}
		if _, seen := each[c.Currency]; !seen {
			order = append(order, c.Currency)
			each[c.Currency] = 0
		}
		totals := each
		if c.Basis == "group" && groupSize > 1 {
			totals = group
		}
		if totals[c.Currency] > math.MaxInt64-amount {
			return nil, fmt.Errorf("%w: costs are too large to add up", apperror.ErrInvalid)
		}
		totals[c.Currency] += amount
	}
	out := make([]Money, len(order))
	for i, currency := range order {
		var share int64
		if g, n := group[currency], int64(groupSize); g > 0 {
			share = g/n + (g%n*2+n-1)/(2*n) // nearest minor unit, halves down
		}
		if each[currency] > math.MaxInt64-share {
			return nil, fmt.Errorf("%w: costs are too large to add up", apperror.ErrInvalid)
		}
		out[i] = Money{Currency: currency, Amount: strconv.FormatInt(each[currency]+share, 10)}
	}
	return out, nil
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
	if name := strings.TrimSpace(in.Name); name != "" {
		if len(name) > 200 {
			return 0, fmt.Errorf("%w: trip name can be up to 200 bytes (fewer characters for non-Latin scripts)", apperror.ErrInvalid)
		}
		trip.Name = name
	}
	if !in.BringCosts {
		trip.Costs = nil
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
			ID: a.ID, Ref: len(content.Activities), Title: a.Title, Category: a.Category, Day: day,
			StartTime: local.Format("15:04"), DurationMinutes: int(math.Ceil(a.EndsAt.Sub(a.StartsAt).Minutes())),
			Place: a.Place, Checklist: checklist,
		})
	}
	for _, p := range src.Prep {
		item := Prep{ID: p.ID, Ref: len(content.Prep), Title: p.Title, Kind: p.Kind}
		if p.ActivityID != nil {
			if ref, ok := activityRefs[*p.ActivityID]; ok {
				item.ActivityRef = &ref
			}
		}
		for date, offset := range map[*string]**int{p.Date: &item.DayOffset, p.DueDate: &item.DueOffset} {
			if date == nil {
				continue
			}
			d, err := parseDate(*date)
			if err != nil {
				return Content{}, 0, err
			}
			days := daysBetween(start, d)
			*offset = &days
		}
		prepRefs[p.ID] = item.Ref
		content.Prep = append(content.Prep, item)
	}
	for _, c := range src.Costs {
		cost := Cost{ID: c.ID, Description: c.Description, Currency: c.Currency, Amount: c.Amount, Basis: c.Basis}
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
		if p.DueOffset != nil {
			due := start.AddDate(0, 0, *p.DueOffset).Format(time.DateOnly)
			item.DueDate = &due
		}
		trip.Prep = append(trip.Prep, item)
	}
	// A cost is dated on its activity's day, else its prep task's date, else the first day.
	for _, c := range t.Content.Costs {
		cost := NewCost{Description: c.Description, Currency: c.Currency, Amount: c.Amount, Basis: c.Basis,
			ActivityRef: c.ActivityRef, PrepRef: c.PrepRef, Date: trip.StartDate}
		if c.ActivityRef != nil && *c.ActivityRef >= 0 && *c.ActivityRef < len(t.Content.Activities) {
			cost.Date = start.AddDate(0, 0, t.Content.Activities[*c.ActivityRef].Day-1).Format(time.DateOnly)
		} else if c.PrepRef != nil && *c.PrepRef >= 0 && *c.PrepRef < len(trip.Prep) && trip.Prep[*c.PrepRef].Date != nil {
			cost.Date = *trip.Prep[*c.PrepRef].Date
		}
		trip.Costs = append(trip.Costs, cost)
	}
	return trip, nil
}
