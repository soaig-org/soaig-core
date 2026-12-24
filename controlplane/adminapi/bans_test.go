package adminapi_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

// banned is a ban that began and ends so many seconds from now.
func banned(workspace, address string, from, to int64) string {
	return fmt.Sprintf(`{"workspace":%q,"address":%q,"country":"FR","route":"orders","attacks":10,"abuse_score":90,"bans":1,"banned_at":%d,"expires_at":%d}`,
		workspace, address, now.Unix()+from, now.Unix()+to)
}

func getBans(t *testing.T, s fakeStore, query string) string {
	t.Helper()
	c := client{t: t, handler: handler(t, s, func() time.Time { return now })}
	var lines []string
	for _, item := range c.do("GET", "/v1/bans"+query, "", http.StatusOK)["items"].([]any) {
		b := item.(map[string]any)
		lines = append(lines, fmt.Sprintf("%v/%v %v until %v", b["workspace"], b["address"], b["country"], b["expires_at"]))
	}
	return strings.Join(lines, "\n")
}

func TestBansAreJoined(t *testing.T) {
	s := fakeStore{
		bans: []store.Report{
			report("", 0, "["+banned("shop", "192.0.2.1", -60, 60)+","+banned("shop", "192.0.2.2", -30, 60)+"]"),
			report("", 0, "["+banned("shop", "192.0.2.1", -20, 120)+","+banned("bank", "192.0.2.1", -90, 60)+"]"),
			report("", 0, "["+banned("shop", "192.0.2.3", -90, 0)+","+banned("shop", "192.0.2.4", -90, 60)+","+banned("shop", "192.0.2.5", -5, 60)+"]"),
			report("", 0, `{"not":"a list"}`),
			report("", 0, "["+banned("deleted", "192.0.2.8", -5, 60)+"]"),
			report("", time.Minute, "["+banned("shop", "192.0.2.6", -5, 60)+"]"),
			report("stolen", 0, "["+banned("shop", "192.0.2.7", -5, 60)+"]"),
		},
		lifted: []config.SnapshotLiftedBan{
			{Workspace: "shop", Address: "192.0.2.4", LiftedAt: now.Unix() - 90}, {Workspace: "shop", Address: "192.0.2.5", LiftedAt: now.Unix() - 90},
		},
		clusters: []store.Cluster{{Name: "stolen"}},
	}
	want := "shop/192.0.2.5 FR until 2026-01-01T00:01:00Z\n" +
		"shop/192.0.2.1 FR until 2026-01-01T00:02:00Z\n" +
		"shop/192.0.2.2 FR until 2026-01-01T00:01:00Z\n" +
		"bank/192.0.2.1 FR until 2026-01-01T00:01:00Z"
	if got := getBans(t, s, ""); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := getBans(t, s, "?workspace=bank"); got != "bank/192.0.2.1 FR until 2026-01-01T00:01:00Z" {
		t.Errorf("got %s", got)
	}
}

func TestBansWithoutDatabase(t *testing.T) {
	for _, s := range []fakeStore{{bansError: errors.New("broken")}, {workspacesError: errors.New("broken")}, {liftedError: errors.New("broken")}} {
		client{t: t, handler: handler(t, s, nil)}.do("GET", "/v1/bans", "", http.StatusInternalServerError)
	}
}

func TestLiftBan(t *testing.T) {
	c, s := newClient(t)
	for address, want := range map[string]string{
		"198.51.100.7": "198.51.100.7", "::ffff:198.51.100.8": "198.51.100.8", "2001:db8:1:2:3::4": "2001:db8:1:2::/64",
		"2001:db8:1:3::%2F64": "2001:db8:1:3::/64",
	} {
		c.do("DELETE", "/v1/workspaces/default/bans/"+address, "", http.StatusNoContent)
		lifted, err := s.LiftedBans(t.Context())
		if err != nil || !strings.Contains(fmt.Sprint(lifted), " "+want+" ") {
			t.Errorf("%s: %v, %v", address, lifted, err)
		}
	}
	for _, address := range []string{"nowhere", "198.51.100.0%2F24", "2001:db8::%2F48", "fe80::1%25eth0"} {
		c.do("DELETE", "/v1/workspaces/default/bans/"+address, "", http.StatusUnprocessableEntity)
	}
	c.do("DELETE", "/v1/workspaces/none/bans/198.51.100.7", "", http.StatusNotFound)
}
