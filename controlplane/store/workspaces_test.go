package store_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

// refused checks that the hosts of a route are what is wrong.
func refused(t *testing.T, err error, reason string) {
	t.Helper()
	var invalid *config.ValidationError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), reason) {
		t.Errorf("got %v, want %q", err, reason)
	}
}

func limitHosts(list []string) func(*store.Settings) {
	return func(limits *store.Settings) { limits.Hosts = list }
}

func limitPlugins(list []string) func(*store.Settings) {
	return func(limits *store.Settings) { limits.Plugins = list }
}

func TestWorkspaceHosts(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	route := func(workspace, name, host string) config.Entity {
		return entity(t, workspace, config.KindRoute, `{"name":"`+name+`","service":"s","hosts":["`+host+`"]}`)
	}
	shop, err := s.CreateWorkspace(ctx, "shop", store.Settings{Hosts: []string{"shop.example.com"}})
	if err != nil || !slices.Equal(shop.Hosts, []string{"shop.example.com"}) {
		t.Fatalf("%+v, %v", shop, err)
	}
	for _, workspace := range []string{"default", "shop"} {
		if _, err := s.Create(ctx, entity(t, workspace, config.KindService, `{"name":"s","host":"s"}`)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Create(ctx, route("shop", "r", "shop.example.com")); err != nil {
		t.Error(err)
	}
	_, err = s.Put(ctx, route("shop", "r", "other.example.com"))
	refused(t, err, `"shop" may not serve other.example.com`)
	_, err = s.Create(ctx, route("default", "thief", "shop.example.com"))
	refused(t, err, `"default" may not serve shop.example.com`)
	declaration := &config.Declaration{Workspace: "default", Entities: map[config.Kind][]config.Entity{
		config.KindRoute: {route("default", "thief", "shop.example.com")},
	}}
	_, err = s.Apply(ctx, declaration, true)
	refused(t, err, `"default" may not serve shop.example.com`)

	// A limit never breaks a route that exists, in any workspace.
	if _, err := s.Create(ctx, route("default", "r", "api.example.com")); err != nil {
		t.Fatal(err)
	}
	before, _ := latest(t, s)
	_, err = s.UpdateWorkspace(ctx, "shop", limitHosts([]string{"*.example.com"}))
	refused(t, err, `"default" may not serve api.example.com`)
	_, err = s.UpdateWorkspace(ctx, "shop", limitHosts([]string{}))
	refused(t, err, `"shop" may not serve shop.example.com`)
	_, err = s.CreateWorkspace(ctx, "new", store.Settings{Hosts: []string{"api.example.com"}})
	refused(t, err, `"default" may not serve api.example.com`)
	if kept, err := s.Workspace(ctx, "shop"); err != nil || !slices.Equal(kept.Hosts, shop.Hosts) {
		t.Errorf("%+v, %v", kept, err)
	}

	if free, err := s.UpdateWorkspace(ctx, "shop", limitHosts(nil)); err != nil || free.Hosts != nil {
		t.Errorf("%+v, %v", free, err)
	}
	if after, _ := latest(t, s); after.Version != before.Version {
		t.Error("the gateways receive a limit that does not concern them")
	}
	if closed, err := s.CreateWorkspace(ctx, "closed", store.Settings{Hosts: []string{}}); err != nil || closed.Hosts == nil {
		t.Errorf("an empty list became no limit: %+v, %v", closed, err)
	}
	if _, err := s.UpdateWorkspace(ctx, "none", limitHosts(nil)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}

	log, err := s.Audit(ctx, store.AuditFilter{Workspace: "shop", Kind: "workspace", Limit: 9})
	if err != nil || len(log) != 2 {
		t.Fatalf("%+v, %v", log, err)
	}
	if log[0].Action != config.ActionUpdate || string(log[0].Before) != `{"type": null, "hosts": ["shop.example.com"], "manager": null, "plugins": null, "client_authorities": null, "client_revocations": null, "automatic_certificates": false}` || string(log[0].After) != `{"type": null, "hosts": null, "manager": null, "plugins": null, "client_authorities": null, "client_revocations": null, "automatic_certificates": false}` {
		t.Errorf("%s: %s, %s", log[0].Action, log[0].Before, log[0].After)
	}
}

// A route without host serves the hosts of its workspace, whenever they change.
func TestRoutesFollowTheirWorkspace(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	if _, err := s.Create(ctx, service(t, "s", "s")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, entity(t, "default", config.KindRoute, `{"name":"r","service":"s","paths":["/"]}`)); err != nil {
		t.Fatal(err)
	}
	published, _ := latest(t, s)
	for _, hosts := range [][]string{{"shop.example.com"}, {"*.example.com", "example.org"}, nil} {
		if _, err := s.UpdateWorkspace(ctx, "default", limitHosts(hosts)); err != nil {
			t.Fatal(err)
		}
		snapshot, body := latest(t, s)
		if snapshot.Version == published.Version || !slices.Equal(body.Routes[0].Hosts, hosts) {
			t.Errorf("version %d serves %v, want %v", snapshot.Version, body.Routes[0].Hosts, hosts)
		}
		published = snapshot
	}
	_, err := s.UpdateWorkspace(ctx, "default", limitHosts([]string{}))
	refused(t, err, `an administrator gave no host to the workspace "default"`)

	// Its document stays without host, or it would stop following.
	if stored, err := s.Get(ctx, "default", config.KindRoute, "r"); err != nil || strings.Contains(string(stored.Spec), "hosts") {
		t.Errorf("%s, %v", stored.Spec, err)
	}
}

func TestWorkspacePlugins(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	plugin := func(name, plugin string) config.Entity {
		return entity(t, "shop", config.KindPlugin, `{"name":"`+name+`","plugin":"`+plugin+`","enabled":false}`)
	}
	shop, err := s.CreateWorkspace(ctx, "shop", store.Settings{Hosts: []string{"shop.example.com"}, Plugins: []string{"key-auth"}})
	if err != nil || !slices.Equal(shop.Plugins, []string{"key-auth"}) {
		t.Fatalf("%+v, %v", shop, err)
	}
	if _, err := s.Create(ctx, plugin("auth", "key-auth")); err != nil {
		t.Fatal(err)
	}
	_, err = s.Create(ctx, plugin("cross", "correlation-id"))
	refused(t, err, `plugin/cross: plugin: the workspace "shop" may not use the plugin correlation-id`)
	declaration := &config.Declaration{Workspace: "shop", Entities: map[config.Kind][]config.Entity{
		config.KindPlugin: {plugin("cross", "correlation-id")},
	}}
	_, err = s.Apply(ctx, declaration, true)
	refused(t, err, `may not use the plugin correlation-id`)

	// A plugin that is in use never disappears: it may be what protects a route.
	_, err = s.UpdateWorkspace(ctx, "shop", limitPlugins([]string{"correlation-id"}))
	refused(t, err, `plugin/auth: plugin: the workspace "shop" may not use the plugin key-auth`)
	_, err = s.UpdateWorkspace(ctx, "shop", limitPlugins([]string{}))
	refused(t, err, `may not use the plugin key-auth`)

	free, err := s.UpdateWorkspace(ctx, "shop", limitPlugins(nil))
	if err != nil || free.Plugins != nil || !slices.Equal(free.Hosts, shop.Hosts) {
		t.Errorf("%+v, %v", free, err)
	}
	if _, err := s.Create(ctx, plugin("cross", "correlation-id")); err != nil {
		t.Error(err)
	}
	if closed, err := s.CreateWorkspace(ctx, "closed", store.Settings{Plugins: []string{}}); err != nil || closed.Plugins == nil {
		t.Errorf("an empty list became no limit: %+v, %v", closed, err)
	}
}

// A failure while the limits are read or saved changes nothing.
func TestWorkspaceHostsFail(t *testing.T) {
	for name, statement := range map[string]string{
		"reading": "ALTER TABLE workspaces RENAME COLUMN created_at TO made_at",
		"saving":  "ALTER TABLE workspaces ADD CHECK (hosts IS NULL)",
		"tracing": "ALTER TABLE audit_log ADD CHECK (kind <> 'workspace')",
	} {
		t.Run(name, func(t *testing.T) {
			url := testdb.New(t)
			s := open(t, url)
			execute(t, url, statement)
			if _, err := s.UpdateWorkspace(t.Context(), "default", limitHosts([]string{"example.com"})); err == nil {
				t.Error("the failure is hidden")
			}
			execute(t, url, "DO $$ BEGIN ASSERT NOT EXISTS (SELECT FROM workspaces WHERE hosts IS NOT NULL); END $$")
		})
	}
	url := testdb.New(t)
	s := open(t, url)
	execute(t, url, "ALTER TABLE workspaces RENAME COLUMN created_at TO made_at")
	if _, err := s.Create(t.Context(), service(t, "s", "s")); err == nil {
		t.Error("a change is saved without checking the limits")
	}
}

func setManager(name *string) func(*store.Settings) {
	return func(settings *store.Settings) { settings.Manager = name }
}

func TestWorkspaceManager(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	ada := store.Profile{FirstName: "Ada", LastName: "Lovelace", Email: "ada@example.com"}
	if _, err := s.CreateUser(ctx, "ada", ada, store.Rights{}, "hash"); err != nil {
		t.Fatal(err)
	}
	name, nobody := "ada", "nobody"
	shop, err := s.CreateWorkspace(ctx, "shop", store.Settings{Hosts: []string{"shop.example.com"}, Manager: &name})
	if err != nil || shop.ManagerProfile == nil || *shop.ManagerProfile != ada {
		t.Fatalf("%+v, %v", shop, err)
	}
	before, _ := latest(t, s)
	saved, err := s.UpdateWorkspace(ctx, "default", setManager(&name))
	if err != nil || saved.ManagerProfile == nil || *saved.ManagerProfile != ada {
		t.Errorf("%+v, %v", saved, err)
	}
	if after, _ := latest(t, s); after.Version != before.Version {
		t.Error("the gateways receive a manager, which does not concern them")
	}
	if _, err := s.UpdateWorkspace(ctx, "default", setManager(&nobody)); !errors.Is(err, store.ErrNoManager) {
		t.Errorf("got %v", err)
	}
	if _, err := s.CreateWorkspace(ctx, "other", store.Settings{Manager: &nobody}); !errors.Is(err, store.ErrNoManager) {
		t.Errorf("got %v", err)
	}
	if free, err := s.UpdateWorkspace(ctx, "default", setManager(nil)); err != nil || free.Manager != nil || free.ManagerProfile != nil {
		t.Errorf("%+v, %v", free, err)
	}

	// The workspace outlives its manager, and keeps its limits.
	if err := s.DeleteUser(ctx, "ada"); err != nil {
		t.Fatal(err)
	}
	left, err := s.Workspace(ctx, "shop")
	if err != nil || left.Manager != nil || left.ManagerProfile != nil || !slices.Equal(left.Hosts, shop.Hosts) {
		t.Errorf("%+v, %v", left, err)
	}
}

func TestWorkspaceType(t *testing.T) {
	s, ctx := open(t, testdb.New(t)), t.Context()
	if old, err := s.Workspace(ctx, "default"); err != nil || old.Type != nil {
		t.Errorf("a type that nobody chose: %+v, %v", old, err)
	}
	production, wrong := store.TypeProduction, "staging"
	shop, err := s.CreateWorkspace(ctx, "shop", store.Settings{Type: &production})
	if err != nil || shop.Type == nil || *shop.Type != production {
		t.Fatalf("%+v, %v", shop, err)
	}
	before, _ := latest(t, s)
	setType := func(value *string) func(*store.Settings) {
		return func(settings *store.Settings) { settings.Type = value }
	}
	if saved, err := s.UpdateWorkspace(ctx, "default", setType(&production)); err != nil || saved.Type == nil || *saved.Type != production {
		t.Errorf("%+v, %v", saved, err)
	}
	if after, _ := latest(t, s); after.Version != before.Version {
		t.Error("the gateways receive a type, which does not concern them")
	}
	if _, err := s.UpdateWorkspace(ctx, "default", setType(&wrong)); err == nil {
		t.Error("the database accepts an unknown type")
	}
}
