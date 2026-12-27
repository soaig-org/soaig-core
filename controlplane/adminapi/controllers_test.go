package adminapi_test

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
	"github.com/soaig-org/soaig-core/internal/testcert"
)

// fakePods knows the tokens of podToken, and counts what it is asked.
type fakePods struct{ asked *int }

func (f fakePods) Verify(_ context.Context, token string) (kubernetes.Pod, error) {
	*f.asked++
	if !strings.HasPrefix(token, "pod.") {
		return kubernetes.Pod{}, errors.New("unknown")
	}
	return kubernetes.Pod{ServiceAccount: kubernetes.ClaimedAccount(token)}, nil
}

// podToken is a token of an account. Only the ones whose issuer is "pod" are valid.
func podToken(issuer, account string) string {
	claims := `{"sub":"system:serviceaccount:` + account + `"}`
	return issuer + "." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".x"
}

func TestTokenReviewsAreLimited(t *testing.T) {
	c, s := newClient(t)
	asked, now := 0, time.Now()
	c.handler = handlerWith(t, s, func(o *adminapi.Options) {
		o.Pods, o.Controllers = fakePods{&asked}, map[string]string{"soaig:ingress": "kubernetes"}
		o.Now = func() time.Time { return now }
	})
	for _, stranger := range []string{podToken("pod", "soaig:other"), "nobody.x.y", "short"} {
		c.as(stranger).do("GET", "/v1/me", "", http.StatusUnauthorized)
	}
	if asked != 0 {
		t.Errorf("Kubernetes was asked %d times about strangers", asked)
	}

	controller, forged := c.as(podToken("pod", "soaig:ingress")), c.as(podToken("forged", "soaig:ingress"))
	for range 10 {
		controller.do("GET", "/v1/me", "", http.StatusOK)
	}
	for range 5 {
		forged.do("GET", "/v1/me", "", http.StatusUnauthorized)
	}
	asked = 0
	forged.do("GET", "/v1/me", "", http.StatusUnauthorized)
	if asked != 0 {
		t.Errorf("Kubernetes was asked %d times after too many refusals", asked)
	}
	now = now.Add(2 * time.Minute)
	controller.do("GET", "/v1/me", "", http.StatusOK)
}

func TestControllers(t *testing.T) {
	c, s := newClient(t)
	withKeys(t, s)
	c.handler = handlerWith(t, s, func(o *adminapi.Options) {
		o.Pods, o.Controllers = fakePods{new(int)}, map[string]string{"soaig:ingress": "kubernetes"}
	})
	const workspace = "/v1/workspaces/kubernetes"
	c.do("POST", "/v1/workspaces", `{"name":"kubernetes"}`, http.StatusCreated)
	controller := c.as(podToken("pod", "soaig:ingress"))
	controller.do("GET", "/v1/workspaces/default", "", http.StatusNotFound)
	controller.do("PUT", "/v1/workspaces/default/config", `{"format":"soaig/v1"}`, http.StatusNotFound)
	controller.do("PUT", workspace, `{}`, http.StatusForbidden)
	controller.do("GET", "/v1/users", "", http.StatusForbidden)

	const services = `"services":[{"name":"orders","host":"orders.test"}]`
	const routes = `"routes":[{"name":"orders","service":"orders","hosts":["shop.test"]}]`
	config := func(sections ...string) string {
		return `{"format":"soaig/v1","workspace":"kubernetes",` + strings.Join(sections, ",") + "}"
	}
	controller.do("PUT", workspace+"/config", config(services, routes), http.StatusOK)

	// People keep the plugins, the consumers and the keys.
	for _, refused := range []struct{ method, path, body string }{
		{"PUT", "/config", config(services)},
		{"PUT", "/config", config(routes)},
		{"POST", "/services", `{"name":"mine","host":"a.test"}`},
		{"PUT", "/routes/orders", `{"name":"orders","service":"orders"}`},
		{"DELETE", "/routes/orders", ""},
	} {
		if code := c.code(c.do(refused.method, workspace+refused.path, refused.body, http.StatusConflict)); code != "managed_by_kubernetes" {
			t.Errorf("%v: got %s", refused, code)
		}
	}
	c.do("PUT", workspace+"/config", config(`"plugins":[{"name":"key","plugin":"key-auth","service":"orders","config":{}}]`), http.StatusOK)

	// The plugins of the controller and the ones of people live side by side.
	const redirect = `"plugins":[{"name":"gateway-api.redirect","plugin":"redirect","route":"orders","config":{"scheme":"https"}}]`
	controller.do("PUT", workspace+"/config", config(`"plugins_prefix":"gateway-api."`, redirect), http.StatusOK)
	c.do("PUT", workspace+"/config", config(`"plugins":[{"name":"key","plugin":"key-auth","service":"orders","config":{}}]`), http.StatusOK)
	controller.do("GET", workspace+"/plugins/gateway-api.redirect", "", http.StatusOK)
	controller.do("GET", workspace+"/plugins/key", "", http.StatusOK)
	const mine = `{"name":"gateway-api.mine","plugin":"key-auth","config":{}}`
	c.do("PUT", workspace+"/config", config(redirect), http.StatusConflict)
	c.do("POST", workspace+"/plugins", mine, http.StatusConflict)
	c.do("PUT", workspace+"/plugins/gateway-api.mine", mine, http.StatusConflict)
	c.do("DELETE", workspace+"/plugins/gateway-api.redirect", "", http.StatusConflict)
	c.do("POST", "/v1/workspaces/default/plugins", mine, http.StatusCreated)
	c.do("POST", "/v1/workspaces/default/services", `{"name":"mine","host":"a.test"}`, http.StatusCreated)
	c.do("PUT", workspace+"/none/x", `{}`, http.StatusNotFound)

	// Without a list, the workspace serves the hosts that its routes name.
	certificate, key := testcert.New(t, time.Now().AddDate(0, 1, 0), "shop.test")
	other, otherKey := testcert.New(t, time.Now().AddDate(0, 1, 0), "other.test")
	const item = onThisMachine + workspace + "/certificates/main"
	controller.do("PUT", onThisMachine+"/v1/workspaces/default/certificates/main", upload(certificate, key), http.StatusForbidden)
	controller.do("PUT", item, upload(other, otherKey), http.StatusUnprocessableEntity)
	if saved := controller.do("PUT", item, upload(certificate, key), http.StatusOK); len(saved["hosts"].([]any)) != 1 {
		t.Errorf("got %v", saved)
	}
	served, err := s.ServedCertificates(t.Context())
	if err != nil || len(served.Certificates) != 1 || served.Certificates[0].Hosts[0] != "shop.test" {
		t.Errorf("got %v, %v", served, err)
	}
	controller.do("DELETE", item, "", http.StatusNoContent)
}

func TestHTTPSIsConfidential(t *testing.T) {
	request := httptest.NewRequest("PUT", "/v1/workspaces/shop/certificates/a%20b", strings.NewReader("{}"))
	request.RemoteAddr, request.Host, request.TLS = "192.0.2.1:1234", "soaig.test", &tls.ConnectionState{}
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	handler(t, fakeStore{}, nil).ServeHTTP(response, request)
	if strings.Contains(response.Body.String(), "clear_text") {
		t.Errorf("got %s", response.Body)
	}
}
