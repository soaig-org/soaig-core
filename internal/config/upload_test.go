package config_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/config"
)

func TestUploadLimits(t *testing.T) {
	limits := config.UploadLimits{"mine": {"shop"}, "closed": {}, "open": nil}
	for name, c := range map[string]struct{ workspace, plugin, want string }{
		"in the list":         {"shop", "mine", ""},
		"another workspace":   {"default", "mine", `plugin/p: plugin: the workspace "default" may not use the plugin mine`},
		"for nobody":          {"shop", "closed", `plugin/p: plugin: the workspace "shop" may not use the plugin closed`},
		"for everyone":        {"shop", "open", ""},
		"not an uploaded one": {"shop", "cors", ""},
	} {
		err := limits.Check([]config.Entity{{Workspace: c.workspace, Kind: config.KindPlugin, Name: "p", Spec: []byte(`{"plugin":"` + c.plugin + `"}`)}})
		if c.want == "" && err != nil || c.want != "" && problems(t, err) != c.want {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestSnapshotOnlyHoldsTheUploadsThatItNeeds(t *testing.T) {
	uploaded := config.SnapshotPackage{Version: "1.0.0", Uploaded: "ab"}
	s := &config.Snapshot{
		GlobalPlugins: []config.SnapshotPlugin{{Plugin: "global"}},
		Routes: []config.SnapshotRoute{
			{Workspace: "a", Plugins: []config.SnapshotPlugin{{Plugin: "of-a"}}},
			{Workspace: "b", Plugins: []config.SnapshotPlugin{{Plugin: "of-b"}}},
		},
		InstalledPlugins: map[string]config.SnapshotPackage{
			"signed": {Version: "1.0.0"}, "global": uploaded, "of-a": uploaded, "of-b": uploaded, "unused": uploaded,
		},
		Clusters: map[string]config.SnapshotCluster{"one": {Workspaces: []string{"a"}}},
	}
	s.KeepUsedUploads()
	part := s.Restrict("one")
	for want, got := range map[string]*config.Snapshot{"global,of-a,of-b,signed": s, "of-a,signed": part} {
		if names := slices.Sorted(maps.Keys(got.InstalledPlugins)); !slices.Equal(names, strings.Split(want, ",")) {
			t.Errorf("got %v, want %s", names, want)
		}
	}
}
