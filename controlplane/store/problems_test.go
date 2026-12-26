package store_test

import (
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

// timeline moves the past of the problems, as a clock would.
type timeline struct {
	*testing.T
	*store.Store
	url string
}

func (l timeline) wait(duration string) {
	l.Helper()
	execute(l.T, l.url, `UPDATE problems SET first_seen_at = first_seen_at - '`+duration+`'::interval,
		last_seen_at = last_seen_at - '`+duration+`'::interval, confirm_at = confirm_at - '`+duration+`'::interval,
		opened_at = opened_at - '`+duration+`'::interval, closed_at = closed_at - '`+duration+`'::interval`)
}

func (l timeline) see(kinds ...string) {
	l.Helper()
	var found []store.FoundProblem
	for _, kind := range kinds {
		found = append(found, store.FoundProblem{
			ProblemKey: store.ProblemKey{Kind: kind, Workspace: "shop"}, Severity: "warning", Message: kind, ConfirmAfter: 8 * time.Second,
		})
	}
	if err := l.SaveProblems(l.Context(), found); err != nil {
		l.Fatal(err)
	}
}

func (l timeline) expect(closed bool, want int) []store.Problem {
	l.Helper()
	problems, err := l.Problems(l.Context(), closed)
	if err != nil || len(problems) != want {
		l.Fatalf("got %+v, %v, want %d problems", problems, err, want)
	}
	return problems
}

func (l timeline) events(closed bool, after int64) []store.ProblemEvent {
	l.Helper()
	events, err := l.ProblemEvents(l.Context(), closed, after, time.Now().Add(-time.Hour), 10)
	if err != nil {
		l.Fatal(err)
	}
	return events
}

func TestLifeOfAProblem(t *testing.T) {
	url := testdb.New(t)
	l := timeline{t, open(t, url), url}
	l.see("a", "blip")
	l.expect(true, 0) // one look is not enough
	l.wait("10 seconds")
	l.see("a")
	opened := l.expect(false, 1)[0]
	if opened.Kind != "a" || opened.Workspace != "shop" || opened.ClosedAt != nil || !opened.LastSeenAt.After(opened.FirstSeenAt) {
		t.Errorf("%+v", opened)
	}
	events := l.events(false, 0)
	if len(events) != 1 || events[0].ID != opened.ID || events[0].At.IsZero() || len(l.events(false, events[0].Sequence)) != 0 {
		t.Errorf("%+v", events)
	}

	// The other one was seen once: it is forgotten, then starts again from nothing.
	l.wait("10 seconds")
	l.see("a")
	l.wait("10 seconds")
	l.see("a", "blip")
	l.expect(true, 1)

	// A short calm does not close it.
	l.wait("2 minutes")
	l.see()
	l.expect(false, 1)
	l.wait("2 minutes")
	l.see()
	l.expect(false, 0)
	if ended := l.expect(true, 1)[0]; ended.ClosedAt == nil || ended.ID != opened.ID {
		t.Errorf("%+v", ended)
	}
	if ended := l.events(true, events[0].Sequence); len(ended) != 1 || ended[0].ID != opened.ID {
		t.Errorf("%+v", ended)
	}
	last, err := l.LastProblemEvent(t.Context())
	if err != nil || last <= events[0].Sequence {
		t.Errorf("%d, %v", last, err)
	}

	// The same problem may come back, and the old one is deleted after a week.
	l.see("a")
	l.wait("10 seconds")
	l.see("a")
	l.expect(true, 2)
	l.wait("8 days")
	l.see("a")
	l.expect(true, 1)
}

func TestProblemsOfAnEarlierWorkspace(t *testing.T) {
	url := testdb.New(t)
	l := timeline{t, open(t, url), url}
	found := func() (bool, int) {
		page, err := l.ProblemsSince(t.Context(), "a", "shop", time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		return l.expect(true, 1)[0].OfEarlierWorkspace, len(page)
	}
	l.see("a")
	l.wait("10 seconds")
	l.see("a")
	if earlier, onPage := found(); earlier || onPage != 1 {
		t.Errorf("%v, %d", earlier, onPage)
	}
	if _, err := l.CreateWorkspace(t.Context(), "shop", store.Settings{}); err != nil {
		t.Fatal(err)
	}
	if earlier, onPage := found(); !earlier || onPage != 0 {
		t.Errorf("%v, %d", earlier, onPage)
	}
	l.see("a")
	if earlier, onPage := found(); earlier || onPage != 1 {
		t.Errorf("%v, %d", earlier, onPage)
	}
}

func TestLastGatewaysOfASilentCluster(t *testing.T) {
	url := testdb.New(t)
	s, ctx := open(t, url), t.Context()
	for _, node := range []store.DataPlane{
		{Name: "down-1", Cluster: "down", Ephemeral: true}, {Name: "down-0", Cluster: "down", Ephemeral: true},
		{Name: "up-1", Cluster: "up", Ephemeral: true}, {Name: "up-2", Cluster: "up", Ephemeral: true},
	} {
		if err := s.SaveDataPlane(ctx, node); err != nil {
			t.Fatal(err)
		}
	}
	execute(t, url, "UPDATE data_planes SET last_seen_at = now() - interval '2 hours' WHERE name IN ('down-1', 'up-1')")
	execute(t, url, "UPDATE data_planes SET last_seen_at = now() - interval '25 hours' WHERE name = 'down-0'")
	if err := s.ForgetEphemeral(ctx, time.Hour); err != nil {
		t.Fatal(err)
	}
	nodes, err := s.DataPlanes(ctx)
	if err != nil || len(nodes) != 2 || nodes[0].Name != "down-1" || nodes[1].Name != "up-2" || !nodes[0].Ephemeral {
		t.Errorf("%+v, %v", nodes, err)
	}
}
