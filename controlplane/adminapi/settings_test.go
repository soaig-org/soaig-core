package adminapi_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/settings"
)

type settingsStore struct {
	fakeStore
	gateways []store.GatewaySettings
	err      error
}

func (s settingsStore) GatewaySettings(context.Context) ([]store.GatewaySettings, error) {
	return s.gateways, s.err
}

func (s settingsStore) Authenticate(context.Context, string, time.Duration) (store.Caller, error) {
	return store.Caller{Name: "alice"}, nil
}

func TestSettings(t *testing.T) {
	s := settingsStore{gateways: []store.GatewaySettings{
		{Name: "a", Cluster: "shop", Settings: []settings.Setting{{Name: "SOAIG_WORKERS", Value: "4", Default: "auto", Changed: true}}},
		{Name: "older"},
	}}
	own := func(o *adminapi.Options) {
		o.Settings = []settings.Setting{{Name: "SOAIG_ADMIN_TOKEN", Changed: true, Hidden: true}}
	}
	c := client{t: t, handler: handlerWith(t, s, own)}
	answer := c.do("GET", "/v1/settings", "", http.StatusOK)
	if first := answer["control_plane"].([]any)[0].(map[string]any); first["name"] != "SOAIG_ADMIN_TOKEN" || first["value"] != nil {
		t.Errorf("%v", first)
	}
	gateways := answer["gateways"].([]any)
	workers := gateways[0].(map[string]any)["settings"].([]any)[0].(map[string]any)
	if workers["value"] != "4" || workers["description"] == nil {
		t.Errorf("%v", workers)
	}
	if older := gateways[1].(map[string]any); older["settings"] != nil {
		t.Errorf("%v", older)
	}

	c.bearer = "someone"
	c.do("GET", "/v1/settings", "", http.StatusForbidden)

	s.err = errors.New("lost")
	c = client{t: t, handler: handlerWith(t, s, own)}
	c.do("GET", "/v1/settings", "", http.StatusInternalServerError)
}
