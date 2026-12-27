package adminapi

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
)

// managedKinds are what a controller writes. The rest of its workspace belongs to people,
// but the plugins whose name starts with managedPlugins.
var managedKinds = []config.Kind{config.KindUpstream, config.KindService, config.KindRoute}

const managedPlugins = "gateway-api."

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
		return caller{}, &apiError{http.StatusUnauthorized, "unauthorized", "Too many tokens were refused. Try again in a minute."}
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
	if !s.managedByOther(r) {
		return nil
	}
	for _, kind := range managedKinds {
		if slices.Contains(kinds, kind) {
			return refusedChange("The " + kind.Plural() + " of this workspace")
		}
	}
	return nil
}

// managedByOther tells whether the workspace has a controller, and the caller is not it.
func (s *server) managedByOther(r *http.Request) bool {
	workspace := r.PathValue("workspace")
	return callerOf(r).manages != workspace && slices.Contains(slices.Collect(maps.Values(s.Controllers)), workspace)
}

func refusedChange(what string) error {
	return &apiError{http.StatusConflict, "managed_by_kubernetes", what + " come from the objects of Kubernetes. Change them there."}
}

func isManagedPlugin(kind config.Kind, name string) bool {
	return kind == config.KindPlugin && strings.HasPrefix(name, managedPlugins)
}

// refuseManagedPlugin keeps people from writing a plugin of the controller.
func (s *server) refuseManagedPlugin(r *http.Request, kind config.Kind, name string) error {
	if isManagedPlugin(kind, name) && s.managedByOther(r) {
		return refusedChange(fmt.Sprintf("The plugins of this workspace whose name starts with %q", managedPlugins))
	}
	return nil
}

// protectManaged does the same for a whole document, that also leaves these plugins alone.
func (s *server) protectManaged(r *http.Request, d *config.Declaration) error {
	if err := s.refuseManaged(r, slices.Collect(maps.Keys(d.Entities))...); err != nil || !s.managedByOther(r) {
		return err
	}
	d.Keep = func(e config.Entity) bool { return isManagedPlugin(e.Kind, e.Name) }
	for _, e := range d.Entities[config.KindPlugin] {
		if err := s.refuseManagedPlugin(r, e.Kind, e.Name); err != nil {
			return err
		}
	}
	return nil
}
