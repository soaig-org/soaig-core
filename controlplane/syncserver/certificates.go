package syncserver

import (
	"encoding/json"
	"slices"

	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// certificateList is the document that dataplane/soaig/certificates.lua reads.
type certificateList struct {
	Certificates []certificate `json:"certificates"`
	// Challenges are the thumbprints to answer to an authority, by host.
	Challenges map[string]string `json:"challenges,omitempty"`
	// Clients are the certificates that the gateway shows to services.
	Clients []client `json:"clients,omitempty"`
}

type client struct {
	Workspace string `json:"workspace"`
	Name      string `json:"name"`
	Chain     string `json:"chain"`
	Key       string `json:"key"`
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
	if p.served == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if part, ready := p.certificateParts[cluster]; ready {
		return part
	}
	receives := func(workspace string) bool {
		return cluster == "" || slices.Contains(p.content.Clusters[cluster].Workspaces, workspace)
	}
	list := certificateList{Certificates: []certificate{}, Challenges: map[string]string{}}
	for _, c := range p.served.Certificates {
		if receives(c.Workspace) {
			list.Certificates = append(list.Certificates, certificate{Hosts: c.Hosts, Chain: c.Chain, Key: string(c.Key)})
		}
	}
	for _, c := range p.served.Challenges {
		if receives(c.Workspace) {
			list.Challenges[c.Host] = c.Thumbprint
		}
	}
	for _, c := range p.served.Clients {
		if receives(c.Workspace) {
			list.Clients = append(list.Clients, client{c.Workspace, c.Name, c.Chain, string(c.Key)})
		}
	}
	body, _ := json.Marshal(list) // strings only
	part := &syncpb.Certificates{Body: body, Signature: p.signer.SignCertificates(body)}
	p.certificateParts[cluster] = part
	return part
}
