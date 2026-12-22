package syncserver

import (
	"context"
	"crypto/x509"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// PodVerifier returns the pod that a token belongs to.
type PodVerifier interface {
	Verify(ctx context.Context, token string) (kubernetes.Pod, error)
}

var errNoIdentity = status.Error(codes.Unauthenticated, "a client certificate with a valid name is required")

// identity is what a connection proves. It never comes from what the agent says.
type identity struct {
	// name is empty when the gateways of a cluster share a certificate.
	name string
	// cluster is empty for a gateway that receives the whole configuration.
	cluster string
	pod     bool
}

// identify is the only place that recognizes a data plane, by a verified
// certificate, or by Kubernetes. A certificate always wins over a token.
func (s *Server) identify(ctx context.Context) (identity, error) {
	if certificate := clientCertificate(ctx); certificate != nil {
		return fromCertificate(certificate)
	}
	token := bearerToken(ctx)
	if s.Pods == nil || token == "" {
		return identity{}, errNoIdentity
	}
	pod, err := s.Pods.Verify(ctx, token)
	if err != nil {
		// The reason stays in the logs of the control plane.
		s.Logger.Warn("data plane refused", "error", err)
		return identity{}, status.Error(codes.Unauthenticated, "the token of the pod is refused")
	}
	return s.fromPod(pod)
}

func fromCertificate(certificate *x509.Certificate) (identity, error) {
	name := certificate.Subject.CommonName
	if !config.ValidName(name) {
		return identity{}, errNoIdentity
	}
	if pki.IsCluster(certificate) {
		return identity{cluster: name}, nil
	}
	return identity{name: name}, nil
}

func (s *Server) fromPod(pod kubernetes.Pod) (identity, error) {
	var cluster string
	if latest, _ := s.current(); latest != nil {
		cluster = latest.clusterOf(pod.ServiceAccount)
	}
	if cluster == "" && !slices.Contains(s.ServiceAccounts, pod.ServiceAccount) {
		s.Logger.Warn("data plane refused", "pod", pod.Name, "error", "no cluster accepts its service account")
		return identity{}, status.Error(codes.Unauthenticated, "the token of the pod is refused")
	}
	if !config.ValidName(pod.Name) {
		return identity{}, errNoIdentity
	}
	return identity{name: pod.Name, cluster: cluster, pod: true}, nil
}

// join names the data plane. What it says about its cluster must be what its
// identity proves: a project that made a mistake must know it, and not receive
// the configuration of another one.
func (i identity) join(hello *syncpb.Hello) (store.DataPlane, error) {
	if hello.GetCluster() != i.cluster {
		return store.DataPlane{}, status.Errorf(codes.PermissionDenied,
			"SOAIG_CLUSTER is %q and the identity of this gateway belongs to %q", hello.GetCluster(), i.cluster)
	}
	if i.name != "" {
		return store.DataPlane{Name: i.name, Cluster: i.cluster, Ephemeral: i.pod}, nil
	}
	name := i.cluster + "." + hello.GetInstanceId()
	if hello.GetInstanceId() == "" || !config.ValidName(name) {
		return store.DataPlane{}, status.Error(codes.InvalidArgument, "a gateway of a cluster needs a valid instance_id")
	}
	return store.DataPlane{Name: name, Cluster: i.cluster, Ephemeral: true}, nil
}

// clientCertificate is the verified certificate of the client, if any.
func clientCertificate(ctx context.Context) *x509.Certificate {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return nil
	}
	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(info.State.VerifiedChains) == 0 {
		return nil
	}
	return info.State.VerifiedChains[0][0]
}

func bearerToken(ctx context.Context) string {
	for _, value := range metadata.ValueFromIncomingContext(ctx, "authorization") {
		if token, ok := strings.CutPrefix(value, "Bearer "); ok {
			return token
		}
	}
	return ""
}
