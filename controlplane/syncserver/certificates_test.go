package syncserver_test

import (
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

func (f *fakeStore) certify(served *store.Served) {
	f.mu.Lock()
	f.certificates = served
	f.mu.Unlock()
}

// certificates returns the next list, once its signature is checked.
func certificates(t *testing.T, s stream) string {
	t.Helper()
	for {
		message, err := s.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if list := message.GetCertificates(); list != nil {
			if !signer.Verifying().VerifyCertificates(list.GetBody(), list.GetSignature()) {
				t.Error("the signature is not valid")
			}
			return string(list.GetBody())
		}
	}
}

func TestCertificates(t *testing.T) {
	f := startWith(t, &fakeStore{
		saved: make(chan store.DataPlane, 100), clusters: map[string]config.SnapshotCluster{"payments": {Workspaces: []string{"payments"}}},
	}, nil, true)
	whole, part := f.connectAs(t, "", "node-1"), f.join(t, "", "payments", "payments", "a1")
	// Nothing is said of the certificates as long as they cannot be read.
	receive(t, whole)
	receive(t, part)

	payments := store.ServedCertificate{Workspace: "payments", Hosts: []string{"pay.test"}, Chain: "c1", Key: []byte("k1")}
	orders := store.ServedCertificate{Workspace: "orders", Hosts: []string{"orders.test"}, Chain: "c2", Key: []byte("k2")}
	f.store.certify(&store.Served{
		Certificates: []store.ServedCertificate{payments, orders},
		Challenges:   []store.ServedChallenge{{Workspace: "orders", Host: "new.test", Thumbprint: "t"}},
	})
	const first, second = `{"hosts":["pay.test"],"chain":"c1","key":"k1"}`, `{"hosts":["orders.test"],"chain":"c2","key":"k2"}`
	if got := certificates(t, whole); got != `{"certificates":[`+first+`,`+second+`],"challenges":{"new.test":"t"}}` {
		t.Errorf("got %s", got)
	}
	if got := certificates(t, part); got != `{"certificates":[`+first+`]}` {
		t.Errorf("the cluster gets %s", got)
	}

	// A failure removes nothing, and a new version does not send them again.
	f.store.certify(nil)
	f.store.publish(2)
	if message, err := whole.Recv(); err != nil || message.GetSnapshot().GetVersion() != 2 {
		t.Errorf("got %v, %v", message, err)
	}
	f.store.certify(&store.Served{Certificates: []store.ServedCertificate{orders}})
	if got := certificates(t, part); got != `{"certificates":[]}` {
		t.Errorf("the cluster gets %s", got)
	}
	f.store.certify(&store.Served{Clients: []store.ServedClient{
		{Workspace: "orders", Name: "a", Chain: "c3", Key: []byte("k3")}, {Workspace: "payments", Name: "b", Chain: "c4", Key: []byte("k4")},
	}})
	if got := certificates(t, part); got != `{"certificates":[],"clients":[{"workspace":"payments","name":"b","chain":"c4","key":"k4"}]}` {
		t.Errorf("the cluster gets %s", got)
	}
}
