package syncserver

import (
	"context"
	"crypto/x509"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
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
	// account is the Kubernetes account of a pod, empty for a certificate.
	account string
	// certificate is nil for a pod.
	certificate *x509.Certificate
}

// moved tells that the cluster of a pod changed since it connected. A certificate
// names its cluster for ever.
func (i identity) moved(latest *publication) bool {
	return i.account != "" && latest.clusterOf(i.account) != i.cluster
}

// identify is the only place that recognizes a data plane, by a verified
// certificate, or by Kubernetes. A certificate always wins over a token.
func (s *Server) identify(ctx context.Context) (identity, error) {
	if certificate := clientCertificate(ctx); certificate != nil {
		identity, err := fromCertificate(certificate)
		if err != nil {
			return identity, err
		}
		return identity, s.stillValid(identity)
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
		return identity{cluster: name, certificate: certificate}, nil
	}
	return identity{name: name, certificate: certificate}, nil
}

// stillValid checks a certificate again while its connection is open: TLS only
// does it at the start.
func (s *Server) stillValid(i identity) error {
	if i.certificate == nil {
		return nil
	}
	name := i.certificate.Subject.CommonName
	if s.Revocations.Revoked(i.certificate) {
		s.Logger.Warn("data plane refused", "certificate", name, "error", "the certificate is revoked")
		s.Refused(name)
		return status.Error(codes.Unauthenticated, "the certificate is revoked")
	}
	if time.Now().After(i.certificate.NotAfter) {
		// Not a refusal: a gateway that renewed its certificate comes back with it.
		s.Logger.Info("the certificate of a connection has expired", "certificate", name)
		return status.Error(codes.Unauthenticated, "the certificate has expired")
	}
	return nil
}

func (s *Server) fromPod(pod kubernetes.Pod) (identity, error) {
	latest, _ := s.current()
	if latest == nil {
		// Taken for a gateway without cluster, it would receive every workspace.
		return identity{}, status.Error(codes.Unavailable, "the clusters are not known yet")
	}
	cluster := latest.clusterOf(pod.ServiceAccount)
	if cluster == "" && !slices.Contains(s.ServiceAccounts, pod.ServiceAccount) {
		s.Logger.Warn("data plane refused", "pod", pod.Name, "error", "no cluster accepts its service account")
		s.Refused(pod.Name)
		return identity{}, status.Error(codes.Unauthenticated, "the token of the pod is refused")
	}
	if !config.ValidName(pod.Name) {
		return identity{}, errNoIdentity
	}
	return identity{name: pod.Name, cluster: cluster, account: pod.ServiceAccount}, nil
}

// lifetime is nil for a pod.
func (i identity) lifetime() (start, end *time.Time) {
	if i.certificate == nil {
		return nil, nil
	}
	return &i.certificate.NotBefore, &i.certificate.NotAfter
}

// line is empty for a pod.
func (i identity) line() string {
	if i.certificate == nil {
		return ""
	}
	return pki.Line(i.certificate)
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
		return store.DataPlane{Name: i.name, Cluster: i.cluster, Ephemeral: i.account != ""}, nil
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
	info, ok := p.AuthInfo.(connectionInfo)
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
