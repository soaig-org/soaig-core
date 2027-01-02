package syncserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// publication is a published snapshot with the certificates of its workspaces, and the
// part of them that each cluster receives.
type publication struct {
	whole   *syncpb.Snapshot
	content config.Snapshot
	signer  pki.SigningKeys
	// served is nil when the certificates cannot be read.
	served *store.Served

	mu               sync.Mutex
	parts            map[string]*syncpb.Snapshot
	certificateParts map[string]*syncpb.Certificates
}

// newPublication checks the signature first: signing a part must not turn what
// someone wrote in the database into a valid snapshot.
func newPublication(s store.Snapshot, served *store.Served, signer pki.SigningKeys) (*publication, error) {
	if !signer.Verifying().Verify(s.Body, s.Signature) {
		return nil, errors.New("no key of " + pki.SigningFile + " signed the published snapshot")
	}
	p := &publication{
		whole:  &syncpb.Snapshot{Version: s.Version, Body: s.Body, Signature: s.Signature},
		signer: signer, served: served,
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

// servedBy keeps the workspaces that a cluster serves.
func (p *publication) servedBy(cluster string, workspaces map[string]bool) map[string]bool {
	kept := map[string]bool{}
	for _, name := range p.content.Clusters[cluster].Workspaces {
		if workspaces[name] {
			kept[name] = true
		}
	}
	return kept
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
	part := &syncpb.Snapshot{Version: p.version(), Body: body, Signature: p.signer.Sign(body)}
	p.parts[cluster] = part
	return part
}
