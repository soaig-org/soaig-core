package adminapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

// maxLiveRequests is how many requests an answer holds: more than anybody reads in a second.
const maxLiveRequests = 200

// answeredRequest is a request that a gateway answered.
type answeredRequest struct {
	At      time.Time `json:"at"`
	Gateway string    `json:"gateway"`
	Cluster string    `json:"cluster,omitempty"`
	liveRequest
	DurationMS float64 `json:"duration_ms"`
}

// liveRequest is what is the same in the document of the gateway and in the answer.
type liveRequest struct {
	RequestID string `json:"request_id"`
	Method    string `json:"method"`
	Host      string `json:"host"`
	Path      string `json:"path"`
	Status    int    `json:"status"`
	Client    string `json:"client"`
	Country   string `json:"country,omitempty"`
	// Workspace, Service and Route are empty when no route matched.
	Workspace string `json:"workspace,omitempty"`
	Service   string `json:"service,omitempty"`
	Route     string `json:"route,omitempty"`
	Consumer  string `json:"consumer,omitempty"`
}

// capturedRequests is written by dataplane/soaig/live.lua. The times are in seconds.
type capturedRequests struct {
	Requests []struct {
		liveRequest
		StartedAt float64 `json:"started_at"`
		Duration  float64 `json:"duration"`
	} `json:"requests"`
	// Skipped counts the requests that the gateway left out, by watch.
	Skipped map[string]int `json:"skipped"`
}

// readable lists the workspaces of the caller, for a watch on all of them.
func (s *server) readable(ctx context.Context) (map[string]bool, error) {
	all, err := s.Store.Workspaces(ctx)
	if err != nil {
		return nil, err
	}
	c, names := callerIn(ctx), map[string]bool{}
	for _, workspace := range all {
		if c.In(workspace.Name) != "" {
			names[workspace.Name] = true
		}
	}
	return names, nil
}

// wantedWatch reads the filters, and keeps the caller to what they may read. Only an
// administrator sees the requests without route, which belong to no workspace.
func (s *server) wantedWatch(r *http.Request) (store.Watch, error) {
	query, c := r.URL.Query(), callerOf(r)
	watch := store.Watch{Cluster: query.Get("cluster"), Service: query.Get("service"), Route: query.Get("route")}
	workspace := query.Get("workspace")
	for _, name := range []string{watch.Cluster, workspace, watch.Service, watch.Route} {
		if name != "" && !config.ValidName(name) {
			return watch, badRequest("cluster, workspace, service and route must be names.")
		}
	}
	switch {
	case workspace != "":
		if c.In(workspace) == "" {
			return watch, noWorkspace(workspace)
		}
		watch.Workspaces = map[string]bool{workspace: true}
	case watch.Service != "" || watch.Route != "":
		return watch, badRequest("A service or a route needs its workspace.")
	case !c.Administrator:
		var err error
		if watch.Workspaces, err = s.readable(r.Context()); err != nil {
			return watch, err
		}
	}
	filter, _ := json.Marshal(watch) // only strings and booleans
	sum := sha256.Sum256(filter)
	watch.ID = hex.EncodeToString(sum[:8])
	return watch, nil
}

func accepts(watch store.Watch, cluster string, r liveRequest) bool {
	return (watch.Cluster == "" || watch.Cluster == cluster) &&
		(watch.Workspaces == nil || watch.Workspaces[r.Workspace]) &&
		(watch.Service == "" || watch.Service == r.Service) && (watch.Route == "" || watch.Route == r.Route)
}

// livePage is what came since the last answer.
type livePage struct {
	Items   []answeredRequest `json:"items"`
	Skipped int               `json:"skipped"`
	// Next is for the parameter after of the next request.
	Next int64 `json:"next"`
}

// add keeps what a gateway says of the requests that the caller watches.
func (p *livePage) add(batch store.LiveBatch, watch store.Watch, clusters []store.Cluster) error {
	p.Next = batch.ID
	var captured capturedRequests
	if err := json.Unmarshal(batch.Content, &captured); err != nil {
		return err
	}
	p.Skipped += captured.Skipped[watch.ID]
	for _, request := range captured.Requests {
		mayTell := request.Workspace == "" || serves(clusters, batch.Cluster, request.Workspace)
		if mayTell && accepts(watch, batch.Cluster, request.liveRequest) {
			p.Items = append(p.Items, answeredRequest{
				At:      time.UnixMilli(int64(request.StartedAt * 1000)).UTC(),
				Gateway: batch.Gateway, Cluster: batch.Cluster, liveRequest: request.liveRequest, DurationMS: request.Duration * 1000,
			})
		}
	}
	return nil
}

// finish sorts the requests of all the gateways, and only keeps the last ones.
func (p *livePage) finish() {
	slices.SortStableFunc(p.Items, func(x, y answeredRequest) int { return x.At.Compare(y.At) })
	if extra := len(p.Items) - maxLiveRequests; extra > 0 {
		p.Items, p.Skipped = p.Items[extra:], p.Skipped+extra
	}
}

func (s *server) readLive(ctx context.Context, watch store.Watch, after int64) (livePage, error) {
	page := livePage{Items: []answeredRequest{}, Next: after}
	batches, err := s.Store.LiveRequests(ctx, after)
	if err != nil {
		return page, err
	}
	clusters, err := s.Store.Clusters(ctx)
	if err != nil {
		return page, err
	}
	for _, batch := range batches {
		if err := page.add(batch, watch, clusters); err != nil {
			s.Logger.Warn("unreadable live requests of a data plane", "data_plane", batch.Gateway, "error", err)
		}
	}
	page.finish()
	return page, nil
}

// listLiveRequests asks the gateways for the requests, as long as someone calls it.
func (s *server) listLiveRequests(w http.ResponseWriter, r *http.Request) error {
	watch, err := s.wantedWatch(r)
	if err != nil {
		return err
	}
	if err := s.Store.KeepWatch(r.Context(), watch); err != nil {
		return err
	}
	raw := r.URL.Query().Get("after")
	if raw == "" {
		last, err := s.Store.LastLiveRequests(r.Context())
		if err != nil {
			return err
		}
		reply(w, http.StatusOK, livePage{Items: []answeredRequest{}, Next: last})
		return nil
	}
	after, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || after < 0 {
		return badRequest("after must be the next of the previous answer.")
	}
	page, err := s.readLive(r.Context(), watch, after)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, page)
	return nil
}
