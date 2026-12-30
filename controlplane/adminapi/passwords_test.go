package adminapi_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/password"
	"github.com/soaig-org/soaig-core/controlplane/store"
)

// formerHash is the one of goodPassword in the versions before 0.13.0.
const formerHash = "pbkdf2-sha256$1000$c2FsdHNhbHRzYWx0c2FsdA$Cf9xjlisAEzRbMZsosxST/5+wkpfUV6uoqiZkYtP6iQ"

func TestAdministratorsNeedLongerPasswords(t *testing.T) {
	const short = "kT9#vLq2wR8z"
	c, _ := newClient(t)
	create := func(name, rights string, status int) {
		t.Helper()
		c.do("POST", "/v1/users", fmt.Sprintf(`{"name":%q,"password":%q,%s}`, name, short, rights), status)
	}
	create("ada", `"administrator":true`, http.StatusUnprocessableEntity)
	create("ada", `"roles":{}`, http.StatusCreated)
	c.do("PUT", "/v1/users/ada", fmt.Sprintf(`{"administrator":true,"roles":{},"password":%q}`, short), http.StatusUnprocessableEntity)
	c.do("PUT", "/v1/users/ada", fmt.Sprintf(`{"administrator":true,"roles":{},"password":%q}`, short+"xyq"), http.StatusOK)
	c.open("ada", short+"xyq").do("PUT", "/v1/me/password",
		fmt.Sprintf(`{"current":%q,"new":%q}`, short+"xyq", short), http.StatusUnprocessableEntity)
}

func TestEasyPasswordsAreRefused(t *testing.T) {
	c, _ := newClient(t)
	for _, easy := range []string{"Password-2026!", "Lovelace-2026!"} {
		body := fmt.Sprintf(`{"name":"ada","last_name":"Lovelace","password":%q}`, easy)
		if got := problem(c.do("POST", "/v1/users", body, http.StatusUnprocessableEntity)); got != "password" {
			t.Errorf("%q is a problem of %q", easy, got)
		}
	}
}

func TestAnotherPasswordIsComparedWithTheProfile(t *testing.T) {
	c, _ := newClient(t)
	c.do("POST", "/v1/users", `{"name":"ada","last_name":"Lovelace","password":"`+goodPassword+`"}`, http.StatusCreated)
	change := func(user, profile, given string, status int) map[string]any {
		t.Helper()
		body := fmt.Sprintf(`{"administrator":false,"roles":{}%s,"password":%q}`, profile, given)
		return c.do("PUT", "/v1/users/"+user, body, status)
	}
	for given, profile := range map[string]string{"Lovelace-2026!": "", "Hopper-Murray-26!": `,"last_name":"Hopper-Murray"`} {
		if got := problem(change("ada", profile, given, http.StatusUnprocessableEntity)); got != "password" {
			t.Errorf("%q is a problem of %q", given, got)
		}
	}
	change("ada", `,"last_name":"Hopper-Murray"`, goodPassword, http.StatusOK)
	change("bob", "", goodPassword, http.StatusNotFound)
}

func TestSignInRenewsAFormerHash(t *testing.T) {
	c, s := newClient(t)
	if _, err := s.CreateUser(t.Context(), "ada", store.Profile{}, store.Rights{}, formerHash); err != nil {
		t.Fatal(err)
	}
	hashAfter := func(given string, status int) string {
		t.Helper()
		c.do("POST", "/v1/session", fmt.Sprintf(`{"name":"ada","password":%q}`, given), status)
		found, err := s.Credentials(t.Context(), "ada")
		if err != nil {
			t.Fatal(err)
		}
		return found.PasswordHash
	}
	if hashAfter("wrong", http.StatusUnauthorized) != formerHash {
		t.Error("a wrong password renewed the hash")
	}
	renewed := hashAfter(goodPassword, http.StatusCreated)
	if password.Former(renewed) {
		t.Error("the hash was not renewed")
	}
	if hashAfter(goodPassword, http.StatusCreated) != renewed {
		t.Error("a current hash was replaced")
	}
}
