package syncserver

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// defaultWatchPeriod is how late a gateway may learn that somebody watches the requests.
const defaultWatchPeriod = time.Second

// watchList is what people watch now, on any instance of the control plane.
type watchList struct {
	mu      sync.Mutex
	watches []store.Watch
	changed chan struct{} // closed when watches is replaced
}

func (l *watchList) current() ([]store.Watch, <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.watches, l.changed
}

func (l *watchList) replace(watches []store.Watch) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(watches)+len(l.watches) == 0 || reflect.DeepEqual(watches, l.watches) {
		return
	}
	l.watches = watches
	close(l.changed)
	l.changed = make(chan struct{})
}

// followWatches reads what people watch. Without the database, nobody can read the requests.
func (s *Server) followWatches(ctx context.Context) {
	for ctx.Err() == nil {
		watches, err := s.Store.Watches(ctx)
		if err != nil && ctx.Err() == nil {
			s.Logger.Warn("cannot read who watches the requests", "error", err)
		}
		s.watches.replace(watches)
		sleep(ctx, s.watchPeriod)
	}
}

// watchesOf returns the watches that a gateway receives, in JSON. It is nil without any. A
// cluster does not learn the names of the workspaces that it does not serve.
func watchesOf(watches []store.Watch, latest *publication, cluster string) []byte {
	var wanted []store.Watch
	for _, watch := range watches {
		if watch.Cluster != "" && watch.Cluster != cluster {
			continue
		}
		if cluster != "" && watch.Workspaces != nil {
			watch.Workspaces = latest.servedBy(cluster, watch.Workspaces)
			if len(watch.Workspaces) == 0 {
				continue
			}
		}
		wanted = append(wanted, watch)
	}
	if wanted == nil {
		return nil
	}
	body, _ := json.Marshal(wanted) // only strings and booleans
	return body
}

func watchMessage(body []byte) *syncpb.ControlMessage {
	return &syncpb.ControlMessage{Message: &syncpb.ControlMessage_Watches{Watches: &syncpb.Watches{Body: body}}}
}

// keepLive saves the requests that a gateway captured, for those who watch.
func (s *Server) keepLive(ctx context.Context, node store.DataPlane, requests *syncpb.LiveRequests) {
	if watches, _ := s.watches.current(); len(watches) == 0 {
		return
	}
	err := s.Store.AddLiveRequests(ctx, store.LiveBatch{Gateway: node.Name, Cluster: node.Cluster, Content: requests.GetBody()})
	if err != nil && ctx.Err() == nil {
		s.Logger.Warn("live requests lost", "data_plane", node.Name, "error", err)
	}
}
