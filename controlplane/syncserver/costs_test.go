package syncserver_test

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// client connects with the certificate of a node, or without any.
func (f fixture) client(t *testing.T, node string) syncpb.ConfigSyncClient {
	t.Helper()
	creds := credentials.NewTLS(nil)
	if node != "" {
		config, err := pki.Gateway{Dir: filepath.Join(f.dir, node)}.TLS()
		if err != nil {
			t.Fatal(err)
		}
		creds = credentials.NewTLS(config)
	}
	conn, err := grpc.NewClient(f.addr, grpc.WithTransportCredentials(creds))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return syncpb.NewConfigSyncClient(conn)
}

func (f fixture) reportCosts(t *testing.T, node string, costs *syncpb.Costs) error {
	t.Helper()
	_, err := f.client(t, node).ReportCosts(t.Context(), costs)
	return err
}

func TestCostsAreSaved(t *testing.T) {
	f := startClusters(t)
	for node, costs := range map[string]*syncpb.Costs{
		"node-1":   {Run: "r1", Sequence: 7, Items: []byte("[]")},
		"payments": {Run: "r2", Sequence: 1, Items: []byte("[]"), Cluster: "payments", InstanceId: "a1"},
	} {
		if err := f.reportCosts(t, node, costs); err != nil {
			t.Fatal(err)
		}
		f.store.mu.Lock()
		got := f.store.costs[len(f.store.costs)-1]
		f.store.mu.Unlock()
		want := map[string]string{"node-1": "node-1", "payments": "payments.a1"}[node]
		if got.Gateway != want || got.Cluster != costs.GetCluster() || got.Run != costs.GetRun() || got.Sequence != costs.GetSequence() || string(got.Items) != "[]" {
			t.Errorf("%s: %+v", node, got)
		}
	}
}

func TestCostsThatCannotBeSaved(t *testing.T) {
	f := startClusters(t)
	valid := &syncpb.Costs{Run: "r1", Sequence: 1, Items: []byte("[]")}
	for name, test := range map[string]struct {
		node  string
		costs *syncpb.Costs
		want  codes.Code
	}{
		"another cluster": {"new", &syncpb.Costs{Run: "r1", Items: []byte("[]"), Cluster: "payments", InstanceId: "a1"}, codes.PermissionDenied},
		"no run":          {"node-1", &syncpb.Costs{Items: []byte("[]")}, codes.InvalidArgument},
		"not JSON":        {"node-1", &syncpb.Costs{Run: "r1", Items: []byte("[")}, codes.InvalidArgument},
		"wrong name":      {"not a name", valid, codes.Unauthenticated},
	} {
		if err := f.reportCosts(t, test.node, test.costs); status.Code(err) != test.want {
			t.Errorf("%s: got %v", name, err)
		}
	}
	f.store.mu.Lock()
	f.store.lostCosts = errors.New("connection reset")
	f.store.mu.Unlock()
	if err := f.reportCosts(t, "node-1", valid); status.Code(err) != codes.Unavailable {
		t.Errorf("lost database: got %v", err)
	}
}

func TestCostsAnswerWhatIsSpent(t *testing.T) {
	f := startClusters(t)
	f.store.mu.Lock()
	f.store.spent = "12.50"
	f.store.mu.Unlock()
	client, report := f.client(t, "node-1"), &syncpb.Costs{Run: "r1", Items: []byte("[]")}
	saved, err := client.ReportCosts(t.Context(), report)
	if err != nil || saved.GetBudgets() != nil {
		t.Errorf("not asked: got %s, %v", saved.GetBudgets(), err)
	}
	report.Budgets = true
	saved, err = client.ReportCosts(t.Context(), report)
	want := `{"month":"` + time.Now().UTC().Format("2006-01") + `","spent":{"b1":12.50,"b1/ann":3}}`
	if err != nil || string(saved.GetBudgets()) != want {
		t.Errorf("got %s, %v", saved.GetBudgets(), err)
	}
	f.store.mu.Lock()
	f.store.lostBudgets = errors.New("connection reset")
	f.store.mu.Unlock()
	if _, err := client.ReportCosts(t.Context(), report); status.Code(err) != codes.Unavailable {
		t.Errorf("lost database: got %v", err)
	}
}
