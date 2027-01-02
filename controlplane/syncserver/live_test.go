package syncserver_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

func (f *fakeStore) Watches(context.Context) ([]store.Watch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.watches, f.lostWatches
}

func (f *fakeStore) AddLiveRequests(_ context.Context, b store.LiveBatch) error {
	f.live <- b
	return errors.New("the disk is full") // logged, never fatal
}

func (f *fakeStore) ForgetLiveRequests(context.Context) error {
	return errors.New("the disk is full") // logged, never fatal
}

// watched returns the next watches.
func watched(t *testing.T, s stream) string {
	t.Helper()
	for {
		message, err := s.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if watches := message.GetWatches(); watches != nil {
			return string(watches.GetBody())
		}
	}
}

func sendLive(t *testing.T, s stream, body string) {
	t.Helper()
	send(t, s, &syncpb.AgentMessage{Message: &syncpb.AgentMessage_LiveRequests{LiveRequests: &syncpb.LiveRequests{Body: []byte(body)}}})
}

func TestGatewaysFollowTheWatches(t *testing.T) {
	f := startWith(t, &fakeStore{
		saved: make(chan store.DataPlane, 100), live: make(chan store.LiveBatch, 10),
		clusters: map[string]config.SnapshotCluster{"payments": {Workspaces: []string{"payments"}}},
	}, nil, true)
	s, member := f.connectAs(t, "", "node-1"), f.join(t, "", "payments", "payments", "abc")
	sendLive(t, s, "nobody watches")

	f.store.set(func(f *fakeStore) {
		f.watches = []store.Watch{
			{ID: "a"}, {ID: "b", Cluster: "payments"}, {ID: "c", Workspaces: map[string]bool{"orders": true}},
			{ID: "d", Workspaces: map[string]bool{"orders": true, "payments": true}, Route: "r"},
		}
	})
	if got, want := watched(t, s), `[{"id":"a"},{"id":"c","workspaces":{"orders":true}},{"id":"d","workspaces":{"orders":true,"payments":true},"route":"r"}]`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	// A cluster does not learn the name of a workspace that it does not serve.
	if got, want := watched(t, member), `[{"id":"a"},{"id":"b","cluster":"payments"},{"id":"d","workspaces":{"payments":true},"route":"r"}]`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	sendLive(t, member, "captured")
	select {
	case got := <-f.store.live:
		if got.Gateway != "payments.abc" || got.Cluster != "payments" || string(got.Content) != "captured" {
			t.Errorf("%+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the requests are lost")
	}

	// Without the database, nobody can read them.
	f.store.set(func(f *fakeStore) { f.watches, f.lostWatches = nil, errors.New("down") })
	if got := watched(t, s); got != "" {
		t.Errorf("got %s", got)
	}
}
