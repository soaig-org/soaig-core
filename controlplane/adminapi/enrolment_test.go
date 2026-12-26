package adminapi_test

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/pki"
)

func TestJoinTokens(t *testing.T) {
	admin, s := newClient(t)
	drawn, failure := 0, error(nil)
	admin.handler = handlerWith(t, s, func(o *adminapi.Options) {
		o.NewJoinToken = func() (string, error) { drawn++; return fmt.Sprintf("token-%d", drawn), failure }
	})
	viewer := admin.signIn("ada", `"roles":{"default":"viewer"}`)
	const path = "/v1/join-tokens"

	created := admin.do("POST", path, `{"name":"edge"}`, http.StatusCreated)
	ends, err := time.Parse(time.RFC3339, created["expires_at"].(string))
	if err != nil || created["token"] != "token-1" || time.Until(ends).Round(time.Minute) != time.Hour {
		t.Errorf("%v, %v", created, err)
	}
	if token, err := s.UseJoinToken(t.Context(), apikey.Hash("token-1"), "key"); err != nil || token.Name != "edge" {
		t.Errorf("%+v, %v", token, err)
	}

	tomorrow := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	admin.do("PUT", "/v1/clusters/payments", `{"workspaces":[]}`, http.StatusOK)
	admin.do("POST", path, fmt.Sprintf(`{"name":"shop","cluster":"payments","expires_at":%q}`, tomorrow), http.StatusCreated)
	if got := names(admin.do("GET", path, "", http.StatusOK)); !slices.Equal(got, []string{"shop"}) {
		t.Errorf("got %v", got)
	}
	for _, body := range []string{
		`{`, `{"name":"a b"}`, `{"name":"shop","cluster":"payments"}`, `{"name":"edge","expires_at":"2020-01-01T00:00:00Z"}`,
		`{"name":"edge","expires_at":"2099-01-01T00:00:00Z"}`, fmt.Sprintf(`{"name":"shop","cluster":"none","expires_at":%q}`, tomorrow),
	} {
		admin.do("POST", path, body, http.StatusUnprocessableEntity)
	}
	viewer.do("GET", path, "", http.StatusForbidden)
	viewer.do("POST", path, `{"name":"edge"}`, http.StatusForbidden)
	viewer.do("DELETE", path+"/shop", "", http.StatusForbidden)
	admin.do("DELETE", path+"/shop", "", http.StatusNoContent)
	admin.do("DELETE", path+"/shop", "", http.StatusNotFound)

	for err, status := range map[error]int{
		pki.ErrNoAuthority: http.StatusConflict, pki.ErrForeignAuthority: http.StatusConflict, errors.New("x"): http.StatusInternalServerError,
	} {
		failure = err
		admin.do("POST", path, `{"name":"edge"}`, status)
	}
}

func TestRemoveDataPlane(t *testing.T) {
	admin, s := newClient(t)
	viewer := admin.signIn("ada", `"roles":{"default":"viewer"}`)
	for name, line := range map[string]string{"edge": "a1", "pod": "", "one": "b1", "two": "b1"} {
		if err := s.SaveDataPlane(t.Context(), store.DataPlane{Name: name, CertificateLine: line}); err != nil {
			t.Fatal(err)
		}
	}
	viewer.do("DELETE", "/v1/data-planes/edge", "", http.StatusForbidden)
	admin.do("DELETE", "/v1/data-planes/edge", "", http.StatusNoContent)
	admin.do("DELETE", "/v1/data-planes/edge", "", http.StatusNotFound)
	admin.do("DELETE", "/v1/data-planes/pod", "", http.StatusConflict)
	admin.do("DELETE", "/v1/data-planes/one", "", http.StatusConflict)
	if got := admin.do("GET", "/v1/audit?kind=data_plane", "", http.StatusOK)["items"].([]any); len(got) != 1 {
		t.Errorf("audit: %v", got)
	}
}
