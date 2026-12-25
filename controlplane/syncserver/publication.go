package syncserver

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// publication is a published snapshot with the certificates of its workspaces, and the
// part of them that each cluster receives.
type publication struct {
	whole   *syncpb.Snapshot
	content config.Snapshot
	signer  ed25519.PrivateKey
	// certificates is nil when they cannot be read.
	certificates []store.ServedCertificate

	mu               sync.Mutex
	parts            map[string]*syncpb.Snapshot
	certificateParts map[string]*syncpb.Certificates
}

// newPublication checks the signature first: signing a part must not turn what
// someone wrote in the database into a valid snapshot.
func newPublication(s store.Snapshot, certificates []store.ServedCertificate, signer ed25519.PrivateKey) (*publication, error) {
	verifying, _ := signer.Public().(ed25519.PublicKey)
	if !ed25519.Verify(verifying, s.Body, s.Signature) {
		return nil, errors.New("the published snapshot has a wrong signature")
	}
	p := &publication{
		whole:  &syncpb.Snapshot{Version: s.Version, Body: s.Body, Signature: s.Signature},
		signer: signer, certificates: certificates,
		parts: map[string]*syncpb.Snapshot{}, certificateParts: map[string]*syncpb.Certificates{},
	}
	if err := json.Unmarshal(s.Body, &p.content); err != nil {
		return nil, fmt.Errorf("reading the published snapshot: %w", err)
	}
	return p, nil
}

func (p *publication) version() uint64 { return p.whole.GetVersion() }

func (p *publication) declares(cluster string) bool {
	_, declared := p.content.Clusters[cluster]
	return declared
}

// clusterOf returns the cluster of a Kubernetes account, empty when it has none.
func (p *publication) clusterOf(account string) string {
	for name, cluster := range p.content.Clusters {
		if slices.Contains(cluster.ServiceAccounts, account) {
			return name
		}
	}
	return ""
}

// of returns what a cluster receives: everything for a gateway without cluster.
func (p *publication) of(cluster string) *syncpb.Snapshot {
	if cluster == "" {
		return p.whole
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if part, ready := p.parts[cluster]; ready {
		return part
	}
	body, _ := json.Marshal(p.content.Restrict(cluster)) // it was read from JSON
	part := &syncpb.Snapshot{Version: p.version(), Body: body, Signature: ed25519.Sign(p.signer, body)}
	p.parts[cluster] = part
	return part
}
