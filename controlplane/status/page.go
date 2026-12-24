package status

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

const (
	// A day with more than this much interruption is red.
	longOutage = time.Hour
	// maxIncidents keeps the page readable for a service that keeps failing.
	maxIncidents = 20
)

// page is what the template shows.
type page struct {
	*words
	Title, Headline, Details, FirstDay, Zone string
	Rows                                     []row
	Cases                                    []incident
}

type row struct {
	Name, StateName, Availability, Summary string
	State                                  state
	Days                                   []day
}

// day is one bar.
type day struct{ Class, Text string }

type incident struct {
	Name, Text string
	Ongoing    bool
	from       time.Time
}

func compose(p store.StatusPage, f facts, w *words) page {
	zone, err := time.LoadLocation(p.TimeZone)
	if err != nil { // checked when it was saved, by a machine that knew it
		zone = time.UTC
	}
	f.now = f.now.In(zone)
	var services []service
	for _, public := range p.Services {
		if s, exists := f.describe(public); exists {
			services = append(services, s)
		}
	}
	first := midnight(f.now, days-1)
	result := page{
		words: w, Title: p.Title, Headline: headline(services, w), Details: details(services, f.now, w),
		FirstDay: w.date(first), Zone: fmt.Sprintf(w.Footer, zone),
	}
	for _, s := range services {
		result.Rows = append(result.Rows, s.row(f.now, w))
		result.Cases = append(result.Cases, s.incidents(span{first, f.now}, w)...)
	}
	slices.SortStableFunc(result.Cases, func(x, y incident) int { return y.from.Compare(x.from) })
	result.Cases = result.Cases[:min(len(result.Cases), maxIncidents)]
	return result
}

// midnight is the beginning of the day, so many days before. A day may have 23 or 25 hours.
func midnight(now time.Time, before int) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day()-before, 0, 0, 0, 0, now.Location())
}

func inState(services []service, wanted state) []service {
	return slices.DeleteFunc(slices.Clone(services), func(s service) bool { return s.state != wanted })
}

func headline(services []service, w *words) string {
	failing := inState(services, down)
	switch {
	case len(failing) == 1:
		return fmt.Sprintf(w.oneDown, failing[0].name)
	case len(failing) > 1:
		return fmt.Sprintf(w.severalDown, len(failing))
	case len(inState(services, unknown)) == len(services):
		return w.nothingKnown
	case len(inState(services, operational)) == len(services):
		return w.allWork
	default:
		return w.noOutage
	}
}

func details(services []service, now time.Time, w *words) string {
	var sentences []string
	failing, working := inState(services, down), len(inState(services, operational))
	// None yet when the clock of the database is ahead of this one.
	if len(failing) == 1 && len(failing[0].outages) > 0 {
		current := failing[0].outages[len(failing[0].outages)-1]
		sentences = append(sentences, fmt.Sprintf(w.since, w.duration(now.Sub(current.from))))
	}
	if len(failing) > 0 && working == len(services)-len(failing) {
		switch {
		case working == 1:
			sentences = append(sentences, w.otherWorks)
		case working > 1:
			sentences = append(sentences, fmt.Sprintf(w.othersWork, working))
		}
	}
	return strings.Join(append(sentences, fmt.Sprintf(w.updated, clock(now))), " ")
}

func (s service) row(now time.Time, w *words) row {
	r := row{Name: s.name, State: s.state, StateName: w.states[s.state], Availability: "–"}
	if share, known := s.availability(spans{{midnight(now, days-1), now}}); known {
		r.Availability = w.percent(share)
	}
	var texts []string
	for before := days - 1; before >= 0; before-- {
		d := s.day(span{midnight(now, before), midnight(now, before-1)}, w)
		r.Days = append(r.Days, d)
		if d.Class == "part" || d.Class == "down" {
			texts = append(texts, d.Text)
		}
	}
	// What a screen reader says of the bars.
	r.Summary = cmp.Or(strings.Join(texts, ". "), w.noInterruption)
	return r
}

func (s service) day(whole span, w *words) day {
	known := both(s.known, spans{whole})
	failed := both(known, s.outages).total()
	d := day{Class: "part", Text: fmt.Sprintf(w.interruption, w.duration(failed))}
	switch {
	case len(known) == 0:
		d = day{Class: "none", Text: w.noData}
	case failed == 0:
		d = day{Class: "ok", Text: w.noInterruption}
	case failed >= longOutage:
		d.Class = "down"
	}
	d.Text = w.date(whole.from) + ", " + d.Text
	return d
}

func (s service) incidents(whole span, w *words) []incident {
	var list []incident
	for _, outage := range both(s.outages, spans{whole}) {
		from, to := outage.from.In(whole.to.Location()), outage.to.In(whole.to.Location())
		i := incident{Name: s.name, from: from, Ongoing: s.state == down && to.Equal(whole.to)}
		if i.Ongoing {
			i.Text = fmt.Sprintf(w.still, w.date(from), clock(from))
		} else {
			i.Text = fmt.Sprintf(w.from, w.date(from), clock(from), clock(to), w.duration(outage.length()))
		}
		list = append(list, i)
	}
	return list
}
