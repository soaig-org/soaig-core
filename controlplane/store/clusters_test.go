package store_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func TestClusters(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	if _, err := s.CreateWorkspace(ctx, "payments", store.Limits{}); err != nil {
		t.Fatal(err)
	}
	before, _ := latest(t, s)
	for range 2 { // each gateway of the cluster does it
		if err := s.RegisterCluster(ctx, "new"); err != nil {
			t.Fatal(err)
		}
	}
	document := config.SnapshotCluster{Workspaces: []string{"payments", "default", "payments"}, ServiceAccounts: []string{"payments:gateway"}}
	saved, err := s.PutCluster(ctx, "payments", document)
	if err != nil || !slices.Equal(saved.Workspaces, []string{"default", "payments"}) {
		t.Fatalf("%+v, %v", saved, err)
	}
	after, body := latest(t, s)
	if after.Version <= before.Version || len(body.Clusters) != 2 || len(body.Clusters["payments"].Workspaces) != 2 {
		t.Errorf("version %d after %d, %+v", after.Version, before.Version, body.Clusters)
	}
	if list, err := s.Clusters(ctx); err != nil || len(list) != 2 || list[0].Name != "new" || len(list[0].Workspaces) != 0 {
		t.Errorf("%+v, %v", list, err)
	}

	var invalid *config.ValidationError
	if _, err := s.PutCluster(ctx, "new", document); !errors.As(err, &invalid) {
		t.Errorf("an account in two clusters: got %v", err)
	}
	if _, err := s.PutCluster(ctx, "new", config.SnapshotCluster{Workspaces: []string{"none"}}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if err := s.DeleteWorkspace(ctx, "payments"); !errors.Is(err, store.ErrNotEmpty) {
		t.Errorf("a workspace that a cluster serves: got %v", err)
	}
	if saved, err = s.PutCluster(ctx, "payments", config.SnapshotCluster{Workspaces: []string{"default"}}); err != nil || len(saved.ServiceAccounts) != 0 {
		t.Errorf("%+v, %v", saved, err)
	}
	if err := s.DeleteWorkspace(ctx, "payments"); err != nil {
		t.Error(err)
	}

	node := store.DataPlane{Name: "payments.a1", Cluster: "payments", Ephemeral: true}
	if err := s.SaveDataPlane(ctx, node); err != nil {
		t.Fatal(err)
	}
	if c, err := s.Cluster(ctx, "payments"); err != nil || c.DataPlanes != 1 {
		t.Errorf("%+v, %v", c, err)
	}
	if err := s.DeleteCluster(ctx, "payments"); !errors.Is(err, store.ErrInUse) {
		t.Errorf("got %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	if err := s.ForgetEphemeral(ctx, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCluster(ctx, "payments"); err != nil {
		t.Error(err)
	}
	if err := s.DeleteCluster(ctx, "payments"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	if _, err := s.Cluster(ctx, "payments"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}

	entries, err := s.Audit(ctx, store.AuditFilter{Kind: "cluster", Limit: 10})
	actions := []config.Action{}
	for _, entry := range entries {
		actions = append(actions, entry.Action)
	}
	if want := []config.Action{config.ActionDelete, config.ActionUpdate, config.ActionCreate, config.ActionCreate}; err != nil || !slices.Equal(actions, want) {
		t.Errorf("%v, %v", actions, err)
	}
}

func TestClusterWritesAreAtomic(t *testing.T) {
	for name, statement := range map[string]string{
		"recording":  "ALTER TABLE audit_log RENAME TO other",
		"publishing": "ALTER TABLE snapshots ADD CHECK (version < 2)",
		"versions":   "DROP SEQUENCE snapshot_version CASCADE",
		"saving":     "ALTER TABLE clusters ADD CHECK (name = 'old'); ALTER TABLE cluster_workspaces ADD CHECK (workspace <> 'default')",
		"deleting":   "CREATE TABLE holders (name text REFERENCES clusters (name)); INSERT INTO holders VALUES ('old')",
	} {
		url := testdb.New(t)
		s := open(t, url)
		if err := s.RegisterCluster(t.Context(), "old"); err != nil {
			t.Fatal(err)
		}
		execute(t, url, statement)
		if name != "deleting" {
			if _, err := s.PutCluster(t.Context(), "old", config.SnapshotCluster{Workspaces: []string{"default"}}); err == nil {
				t.Errorf("%s: PutCluster succeeded", name)
			}
		}
		if name != "saving" {
			if err := s.DeleteCluster(t.Context(), "old"); err == nil {
				t.Errorf("%s: DeleteCluster succeeded", name)
			}
		}
		execute(t, url, `DO $$ BEGIN
			ASSERT (SELECT count(*) = 1 FROM clusters); ASSERT NOT EXISTS (SELECT FROM cluster_workspaces); END $$`)
	}
}
