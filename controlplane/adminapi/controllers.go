package adminapi

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
)

// managedKinds are what a controller writes. The rest of its workspace belongs to people.
var managedKinds = []config.Kind{config.KindService, config.KindRoute}

// PodVerifier returns the pod that a token belongs to.
type PodVerifier interface {
	Verify(ctx context.Context, token string) (kubernetes.Pod, error)
}

// namesController tells whether a token says that it belongs to a controller. The ones of
// Soaig say nothing.
func (s *server) namesController(token string) bool {
	_, known := s.Controllers[kubernetes.ClaimedAccount(token)]
	return known
}

// identifyPod finds the controller behind a token of Kubernetes. It edits its workspace only.
// Anybody can write the name of a controller in a token: each address has a limited number
// of refusals, so that Kubernetes does not answer for all of them.
func (s *server) identifyPod(r *http.Request, token string) (caller, error) {
	ctx, address := r.Context(), s.Addresses.client(r).String()
	if !s.reviews.start(address, s.Now()) {
		return caller{}, &apiError{http.StatusTooManyRequests, "too_many_attempts", "Too many tokens were refused. Try again in a minute."}
	}
	pod, err := s.Pods.Verify(ctx, token)
	if err != nil {
		s.Logger.WarnContext(ctx, "a token of Kubernetes is refused", "error", err)
		return caller{}, store.ErrNotFound
	}
	workspace, known := s.Controllers[pod.ServiceAccount]
	if !known {
		return caller{}, store.ErrNotFound
	}
	s.reviews.succeed(address)
	rights := store.Rights{Roles: map[string]store.Role{workspace: store.RoleEditor}}
	return caller{Caller: store.Caller{Name: pod.ServiceAccount, Rights: rights}, manages: workspace}, nil
}

// refuseManaged keeps people from writing what the controller of the workspace would undo.
func (s *server) refuseManaged(r *http.Request, kinds ...config.Kind) error {
	workspace := r.PathValue("workspace")
	if callerOf(r).manages == workspace || !slices.Contains(slices.Collect(maps.Values(s.Controllers)), workspace) {
		return nil
	}
	for _, kind := range managedKinds {
		if slices.Contains(kinds, kind) {
			return &apiError{http.StatusConflict, "managed_by_kubernetes", fmt.Sprintf(
				"The %s of this workspace come from the Ingress objects of Kubernetes. Change them there.", kind.Plural())}
		}
	}
	return nil
}
