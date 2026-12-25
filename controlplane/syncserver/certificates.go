package syncserver

import (
	"encoding/json"
	"slices"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// certificateList is the document that dataplane/soaig/certificates.lua reads.
type certificateList struct {
	Certificates []certificate `json:"certificates"`
}

// certificate is in the list before the ones that expire sooner.
type certificate struct {
	Hosts []string `json:"hosts"`
	Chain string   `json:"chain"`
	Key   string   `json:"key"`
}

// certificatesOf returns what a cluster receives: every certificate for a gateway without
// cluster. It returns nil when the control plane could not read them: the gateways then
// keep the ones that they have.
func (p *publication) certificatesOf(cluster string) *syncpb.Certificates {
	if p.certificates == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if part, ready := p.certificateParts[cluster]; ready {
		return part
	}
	list := certificateList{Certificates: []certificate{}}
	for _, c := range p.certificates {
		if cluster == "" || slices.Contains(p.content.Clusters[cluster].Workspaces, c.Workspace) {
			list.Certificates = append(list.Certificates, certificate{Hosts: c.Hosts, Chain: c.Chain, Key: string(c.Key)})
		}
	}
	body, _ := json.Marshal(list) // strings only
	part := &syncpb.Certificates{Body: body, Signature: pki.SignCertificates(p.signer, body)}
	p.certificateParts[cluster] = part
	return part
}

// sameCertificates tells whether the gateways already have these certificates.
func sameCertificates(a, b []store.ServedCertificate) bool {
	return (a == nil) == (b == nil) && slices.EqualFunc(a, b, func(a, b store.ServedCertificate) bool {
		return a.Workspace == b.Workspace && slices.Equal(a.Hosts, b.Hosts) && a.Chain == b.Chain && string(a.Key) == string(b.Key)
	})
}
