package adminapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
)

// browser sends a request as a page would, with its cookies.
func (c client) browser(method, path, authorization string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	c.t.Helper()
	request := httptest.NewRequest(method, path, nil)
	request.Header.Set("Authorization", authorization)
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	c.handler.ServeHTTP(response, request)
	checkContract(c.t, method, path, response)
	return response
}

// cut exchanges a token for its two halves.
func (c client) cut(bearer string) (authorization string, cookie *http.Cookie) {
	c.t.Helper()
	response := c.browser("PUT", "/v1/session", "Bearer "+bearer)
	var answer struct{ Key string }
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil || len(response.Result().Cookies()) != 1 {
		c.t.Fatalf("%d %s, %v", response.Code, response.Body, err)
	}
	cookie = response.Result().Cookies()[0]
	if strings.Contains(cookie.Value+answer.Key, bearer) {
		c.t.Error("one half holds the token")
	}
	return "Session " + answer.Key, cookie
}

func TestSessionInTwoHalves(t *testing.T) {
	c, _ := newClient(t)
	ada := c.signIn("ada", `"roles":{}`)
	key, cookie := c.cut(ada.bearer)
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/v1/" || cookie.Secure {
		t.Errorf("%+v", cookie)
	}
	if life := time.Duration(cookie.MaxAge) * time.Second; life < 11*time.Hour || life > 12*time.Hour {
		t.Errorf("the cookie lasts %v", life)
	}
	otherKey, other := c.cut(ada.bearer)
	if other.Name == cookie.Name || other.Value == cookie.Value {
		t.Error("two tabs share a cookie")
	}

	short, broken := *cookie, *cookie
	short.Value, broken.Value = "AAAA", "?"
	for name, test := range map[string]struct {
		authorization string
		cookie        *http.Cookie
		want          int
	}{
		"both halves":     {key, cookie, http.StatusOK},
		"no cookie":       {key, &http.Cookie{Name: "a", Value: "b"}, http.StatusUnauthorized},
		"no key":          {"", cookie, http.StatusUnauthorized},
		"empty key":       {"Session ", cookie, http.StatusUnauthorized},
		"broken key":      {"Session ?", cookie, http.StatusUnauthorized},
		"key as a token":  {strings.Replace(key, "Session", "Bearer", 1), cookie, http.StatusUnauthorized},
		"other tab":       {otherKey, cookie, http.StatusUnauthorized},
		"shorter cookie":  {key, &short, http.StatusUnauthorized},
		"broken cookie":   {key, &broken, http.StatusUnauthorized},
		"token of before": {"Bearer " + ada.bearer, cookie, http.StatusOK},
	} {
		if got := c.browser("GET", "/v1/me", test.authorization, test.cookie); got.Code != test.want {
			t.Errorf("%s: got %d", name, got.Code)
		}
	}

	closed := c.browser("DELETE", "/v1/session", key, cookie)
	if gone := closed.Result().Cookies(); closed.Code != http.StatusNoContent || len(gone) != 1 || gone[0].Name != cookie.Name || gone[0].MaxAge >= 0 {
		t.Errorf("%d, %+v", closed.Code, gone)
	}
	if got := c.browser("GET", "/v1/me", otherKey, other); got.Code != http.StatusUnauthorized {
		t.Errorf("the session is still open: %d", got.Code)
	}
}

func TestAdministratorTokenInTwoHalves(t *testing.T) {
	c := client{t: t, handler: handler(t, fakeStore{}, nil)}
	key, cookie := c.cut(token)
	if cookie.MaxAge != 0 {
		t.Errorf("the cookie outlives the browser: %+v", cookie)
	}
	if got := c.browser("GET", "/v1/me", key, cookie); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "admin-token") {
		t.Errorf("%d %s", got.Code, got.Body)
	}
}

func TestHTTPSOfABrowser(t *testing.T) {
	h := handlerWith(t, fakeStore{}, func(o *adminapi.Options) {
		o.HSTS = true
		o.Addresses.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	})
	for name, test := range map[string]struct {
		address              string
		peer, scheme, origin string
		secure, hsts         bool
	}{
		"clear":           {"http://soaig.test", "192.0.2.1:1", "", "http://soaig.test", false, false},
		"HTTPS":           {"https://soaig.test", "192.0.2.1:1", "", "", true, true},
		"own machine":     {"https://localhost:8001", "192.0.2.1:1", "", "", true, false},
		"local proxy":     {"http://localhost:8001", "10.0.0.1:1", "https", "", true, true},
		"trusted proxy":   {"http://soaig.test", "10.0.0.1:1", "https", "", true, true},
		"unknown proxy":   {"http://soaig.test", "192.0.2.1:1", "https", "https://soaig.test", true, false},
		"proxy, in clear": {"http://soaig.test", "10.0.0.1:1", "http", "http://soaig.test", false, false},
	} {
		request := httptest.NewRequest("PUT", test.address+"/v1/session", nil)
		request.RemoteAddr = test.peer
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("X-Forwarded-Proto", test.scheme)
		request.Header.Set("Origin", test.origin)
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		if cookies := response.Result().Cookies(); len(cookies) != 1 || cookies[0].Secure != test.secure {
			t.Errorf("%s: %+v", name, cookies)
		}
		if hsts := response.Header().Get("Strict-Transport-Security") != ""; hsts != test.hsts {
			t.Errorf("%s: HSTS %v", name, hsts)
		}
	}
}

func TestSessionSettings(t *testing.T) {
	_, s := newClient(t)
	c := client{t: t, handler: handlerWith(t, s, func(o *adminapi.Options) {
		o.SessionDuration, o.IdleTimeout = time.Hour, 30*time.Minute
	})}
	me := c.signIn("ada", `"roles":{}`).do("GET", "/v1/me", "", http.StatusOK)
	end, err := time.Parse(time.RFC3339, me["expires_at"].(string))
	if err != nil || time.Until(end) > time.Hour || me["idle_minutes"] != 30.0 {
		t.Errorf("%v, %v", me, err)
	}
}

func TestHTTPSOnly(t *testing.T) {
	_, s := newClient(t)
	for origin, refused := range map[string]bool{
		"http://soaig.test": true, "http://192.0.2.1:8001": true, "HTTP://soaig.test": true, "http://localhost.soaig.test": true,
		"https://soaig.test": false, "http://localhost:8001": false, "http://127.0.0.1:8001": false, "http://[::1]:8001": false,
		"": false, "null": false,
	} {
		for _, httpsOnly := range []bool{true, false} {
			h := handlerWith(t, s, func(o *adminapi.Options) { o.HTTPSOnly = httpsOnly })
			// The page asks for its own files with an Origin: it has to open, to explain.
			reading := httptest.NewRequest("GET", "/v1/session/methods", nil)
			reading.Header.Set("Origin", origin)
			methods := httptest.NewRecorder()
			h.ServeHTTP(methods, reading)
			if methods.Code != http.StatusOK || !strings.Contains(methods.Body.String(), fmt.Sprintf(`"https_only":%v`, httpsOnly)) {
				t.Errorf("%d %s", methods.Code, methods.Body)
			}
			request := httptest.NewRequest("POST", "/v1/session", strings.NewReader(`{"name":"ada","password":"wrong"}`))
			request.Header.Set("Origin", origin)
			response := httptest.NewRecorder()
			h.ServeHTTP(response, request)
			if got := strings.Contains(response.Body.String(), "https_required"); got != (refused && httpsOnly) {
				t.Errorf("%q, %v: %d %s", origin, httpsOnly, response.Code, response.Body)
			}
		}
	}
}

func TestSignOutInHTTP(t *testing.T) {
	_, s := newClient(t)
	c := client{t: t, handler: handlerWith(t, s, func(o *adminapi.Options) { o.HTTPSOnly = true })}
	ada := c.signIn("ada", `"roles":{}`)
	// In this order: nothing works once the session is closed.
	for _, test := range []struct {
		path     string
		expected int
	}{{"/v1/users/ada", http.StatusForbidden}, {"/v1/session", http.StatusNoContent}} {
		request := httptest.NewRequest("DELETE", test.path, nil)
		request.Header.Set("Authorization", "Bearer "+ada.bearer)
		request.Header.Set("Origin", "http://soaig.test")
		response := httptest.NewRecorder()
		c.handler.ServeHTTP(response, request)
		if response.Code != test.expected {
			t.Errorf("%s: %d %s", test.path, response.Code, response.Body)
		}
	}
	ada.do("GET", "/v1/me", "", http.StatusUnauthorized)
}
