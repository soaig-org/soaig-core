package adminapi_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/password"
	"github.com/soaig-org/soaig-core/controlplane/store"
)

const goodPassword = "correct horse battery"

// signIn creates a user and returns a client with their session.
func (c client) signIn(name, rights string) client {
	c.t.Helper()
	c.do("POST", "/v1/users", fmt.Sprintf(`{"name":%q,"password":%q,%s}`, name, goodPassword, rights), http.StatusCreated)
	return c.open(name, goodPassword)
}

func (c client) open(name, secret string) client {
	c.t.Helper()
	session := c.do("POST", "/v1/session", fmt.Sprintf(`{"name":%q,"password":%q}`, name, secret), http.StatusCreated)
	return c.as(session["token"].(string))
}

// Each role is tried on each kind of operation.
func TestRoles(t *testing.T) {
	admin, _ := newClient(t)
	admin.do("POST", "/v1/workspaces", `{"name":"payments"}`, http.StatusCreated)
	admin.do("POST", "/v1/workspaces", `{"name":"other"}`, http.StatusCreated)
	admin.do("POST", "/v1/workspaces/payments/consumers", `{"name":"seed"}`, http.StatusCreated)
	callers := []client{
		admin.signIn("root", `"administrator":true`),
		admin.signIn("editor", `"roles":{"payments":"editor"}`),
		admin.signIn("viewer", `"roles":{"payments":"viewer"}`),
		admin.signIn("reader", `"roles":{"*":"viewer"}`),
		admin.signIn("nobody", `"roles":{}`),
		admin.signIn("excluded", `"roles":{"*":"editor","payments":"none"}`),
	}
	const document = `{"name":"c"}`
	for _, c := range []struct {
		method, path, body string
		want               [6]int // root, editor, viewer, reader, nobody, excluded
	}{
		{"GET", "/v1/workspaces/payments", "", [6]int{200, 200, 200, 200, 404, 404}},
		{"GET", "/v1/workspaces/other", "", [6]int{200, 404, 404, 200, 404, 200}},
		{"GET", "/v1/workspaces/payments/consumers", "", [6]int{200, 200, 200, 200, 404, 404}},
		{"GET", "/v1/workspaces/payments/consumers/seed", "", [6]int{200, 200, 200, 200, 404, 404}},
		{"PUT", "/v1/workspaces/payments/consumers/c", document, [6]int{200, 200, 403, 403, 404, 404}},
		{"POST", "/v1/workspaces/payments/consumers", document, [6]int{409, 409, 403, 403, 404, 404}},
		{"PUT", "/v1/workspaces/payments/config", "format: soaig/v1\nworkspace: payments\n", [6]int{200, 200, 403, 403, 404, 404}},
		{"PUT", "/v1/workspaces/other/consumers/c", document, [6]int{200, 404, 404, 403, 404, 200}},
		{"DELETE", "/v1/workspaces/payments/consumers/none", "", [6]int{404, 404, 403, 403, 404, 404}},
		{"POST", "/v1/workspaces", `{"name":"payments"}`, [6]int{409, 403, 403, 403, 403, 403}},
		{"PUT", "/v1/workspaces/payments", `{"hosts":null}`, [6]int{200, 403, 403, 403, 403, 403}},
		{"DELETE", "/v1/workspaces/default", "", [6]int{409, 403, 403, 403, 403, 403}},
		{"GET", "/v1/users", "", [6]int{200, 403, 403, 403, 403, 403}},
		{"GET", "/v1/users/root", "", [6]int{200, 403, 403, 403, 403, 403}},
		{"DELETE", "/v1/users/none", "", [6]int{404, 403, 403, 403, 403, 403}},
		{"GET", "/v1/data-planes", "", [6]int{200, 200, 200, 200, 200, 200}},
		{"GET", "/v1/snapshot", "", [6]int{200, 200, 200, 200, 200, 200}},
		{"GET", "/v1/plugins", "", [6]int{200, 200, 200, 200, 200, 200}},
		// Everyone reaches the marketplace, which is off here. Only an administrator installs.
		{"GET", "/v1/marketplace", "", [6]int{409, 409, 409, 409, 409, 409}},
		{"PUT", "/v1/installed-plugins/hello", "{}", [6]int{409, 403, 403, 403, 403, 403}},
		{"DELETE", "/v1/installed-plugins/hello", "", [6]int{404, 403, 403, 403, 403, 403}},
		{"POST", "/v1/mcp/tools", "openapi: 3.1.0", [6]int{200, 200, 200, 200, 200, 200}},
		{"POST", "/v1/filters/preview", "[]", [6]int{422, 422, 422, 422, 422, 422}},
		{"GET", "/v1/me", "", [6]int{200, 200, 200, 200, 200, 200}},
		{"GET", "/v1/audit", "", [6]int{200, 403, 403, 200, 403, 403}},
		{"GET", "/v1/audit?workspace=payments", "", [6]int{200, 200, 200, 200, 404, 404}},
		{"GET", "/v1/audit?workspace=other", "", [6]int{200, 404, 404, 200, 404, 200}},
	} {
		for i, caller := range callers {
			caller.do(c.method, c.path, c.body, c.want[i])
		}
	}

	for i, want := range [][]string{{"default", "other", "payments"}, {"payments"}, {"payments"}, {"default", "other", "payments"}, nil, {"default", "other"}} {
		if got := names(callers[i].do("GET", "/v1/workspaces", "", http.StatusOK)); !slices.Equal(got, want) {
			t.Errorf("caller %d sees %v, want %v", i, got, want)
		}
	}
}

func TestMe(t *testing.T) {
	admin, _ := newClient(t)
	if me := admin.do("GET", "/v1/me", "", http.StatusOK); me["name"] != "admin-token" || me["administrator"] != true || me["expires_at"] != nil {
		t.Errorf("%v", me)
	}
	admin.do("GET", "/v1/me/tokens", "", http.StatusForbidden)
	admin.do("DELETE", "/v1/session", "", http.StatusNoContent)

	me := admin.signIn("ada", `"roles":{"default":"viewer"}`).do("GET", "/v1/me", "", http.StatusOK)
	if me["name"] != "ada" || me["administrator"] != false || me["roles"].(map[string]any)["default"] != "viewer" || me["expires_at"] == nil {
		t.Errorf("%v", me)
	}
}

func TestSessions(t *testing.T) {
	admin, _ := newClient(t)
	ada := admin.signIn("ada", `"roles":{}`)
	ada.do("DELETE", "/v1/session", "", http.StatusNoContent)
	ada.do("GET", "/v1/me", "", http.StatusUnauthorized)

	for _, body := range []string{`{"name":"ada","password":"wrong"}`, `{"name":"none","password":"wrong"}`} {
		admin.do("POST", "/v1/session", body, http.StatusUnauthorized)
	}
	admin.do("POST", "/v1/session", "{", http.StatusUnprocessableEntity)
	admin.do("POST", "/v1/session", strings.Repeat(" ", 11<<20), http.StatusRequestEntityTooLarge)
}

func TestPasswordsCannotBeGuessed(t *testing.T) {
	_, s := newClient(t)
	clock := time.Now()
	c := client{t: t, handler: handler(t, s, func() time.Time { return clock })}
	c.signIn("ada", `"roles":{}`)
	for range 5 {
		c.do("POST", "/v1/session", `{"name":"ada","password":"wrong"}`, http.StatusUnauthorized)
	}
	c.do("POST", "/v1/session", fmt.Sprintf(`{"name":"ada","password":%q}`, goodPassword), http.StatusTooManyRequests)
	clock = clock.Add(2 * time.Minute)
	c.open("ada", goodPassword)
}

func TestChangePassword(t *testing.T) {
	admin, _ := newClient(t)
	first := admin.signIn("ada", `"roles":{}`)
	second := admin.open("ada", goodPassword)
	const path, better = "/v1/me/password", "an even better password"
	change := func(current, wanted string, status int) map[string]any {
		return first.do("PUT", path, fmt.Sprintf(`{"current":%q,"new":%q}`, current, wanted), status)
	}
	refused := change("wrong", better, http.StatusUnprocessableEntity)
	if got := refused["error"].(map[string]any)["problems"].([]any)[0].(map[string]any)["path"]; got != "current" {
		t.Errorf("got %v", got)
	}
	change(goodPassword, "short", http.StatusUnprocessableEntity)
	first.do("PUT", path, "{", http.StatusUnprocessableEntity)
	change(goodPassword, better, http.StatusNoContent)
	first.do("GET", "/v1/me", "", http.StatusOK)
	second.do("GET", "/v1/me", "", http.StatusUnauthorized)
	admin.open("ada", better)
	for range 5 {
		change("wrong", goodPassword, http.StatusUnprocessableEntity)
	}
	change(better, goodPassword, http.StatusTooManyRequests)
}

func TestTokens(t *testing.T) {
	admin, _ := newClient(t)
	ada := admin.signIn("ada", `"roles":{"default":"editor"}`)
	const path = "/v1/me/tokens"
	body := func(name string, duration time.Duration) string {
		return fmt.Sprintf(`{"name":%q,"expires_at":%q}`, name, time.Now().Add(duration).Format(time.RFC3339))
	}
	created := ada.do("POST", path, body("ci", time.Hour), http.StatusCreated)
	ada.do("POST", path, body("ci", time.Hour), http.StatusConflict)
	script := ada.as(created["token"].(string))
	script.do("PUT", "/v1/workspaces/default/consumers/c", `{"name":"c"}`, http.StatusOK)
	script.do("DELETE", "/v1/session", "", http.StatusNoContent)
	script.do("GET", "/v1/me", "", http.StatusOK) // signing out is for sessions

	for _, wrong := range []string{"{", body("a b", time.Hour), body("past", -time.Hour), body("long", 400*24*time.Hour), `{"name":"x"}`} {
		ada.do("POST", path, wrong, http.StatusUnprocessableEntity)
	}
	list := ada.do("GET", path, "", http.StatusOK)
	if got := names(list); !slices.Equal(got, []string{"ci"}) || list["items"].([]any)[0].(map[string]any)["token"] != nil {
		t.Errorf("%v", list)
	}
	ada.do("DELETE", path+"/ci", "", http.StatusNoContent)
	ada.do("DELETE", path+"/ci", "", http.StatusNotFound)
	script.do("GET", "/v1/me", "", http.StatusUnauthorized)
}

func TestUsers(t *testing.T) {
	c, _ := newClient(t)
	ada := c.signIn("ada", `"roles":{"default":"viewer"}`)
	c.do("POST", "/v1/users", fmt.Sprintf(`{"name":"ada","password":%q}`, goodPassword), http.StatusConflict)
	bob := c.do("POST", "/v1/users", fmt.Sprintf(`{"name":"bob","password":%q}`, goodPassword), http.StatusCreated)
	if len(bob["roles"].(map[string]any)) != 0 || bob["administrator"] != false || bob["password"] != nil {
		t.Errorf("%v", bob)
	}
	for _, body := range []string{
		"{",
		`{"name":"x","password":"short"}`,
		fmt.Sprintf(`{"name":"a b","password":%q}`, goodPassword),
		fmt.Sprintf(`{"name":"admin-token","password":%q}`, goodPassword),
		fmt.Sprintf(`{"name":"x","password":%q,"admin":true}`, goodPassword),
		fmt.Sprintf(`{"name":"x","password":%q,"roles":{"default":"owner"}}`, goodPassword),
		fmt.Sprintf(`{"name":"x","password":%q,"roles":{"none":"viewer"}}`, goodPassword),
		fmt.Sprintf(`{"name":"x","password":%q,"roles":{"*":"none"}}`, goodPassword),
	} {
		c.do("POST", "/v1/users", body, http.StatusUnprocessableEntity)
	}
	page := c.do("GET", "/v1/users?limit=1", "", http.StatusOK)
	if got := names(page); !slices.Equal(got, []string{"ada"}) || page["next"] != "ada" {
		t.Errorf("%v", page)
	}
	if got := names(c.do("GET", "/v1/users?after=ada", "", http.StatusOK)); !slices.Equal(got, []string{"bob"}) {
		t.Errorf("%v", got)
	}
	c.do("GET", "/v1/users?limit=0", "", http.StatusBadRequest)

	const path = "/v1/users/ada"
	// A right removed applies to the next request.
	c.do("PUT", path, `{"administrator":false,"roles":{}}`, http.StatusOK)
	ada.do("GET", "/v1/workspaces/default", "", http.StatusNotFound)
	c.do("PUT", path, `{"administrator":false,"roles":{},"password":"a brand new password"}`, http.StatusOK)
	ada.do("GET", "/v1/me", "", http.StatusUnauthorized)
	c.open("ada", "a brand new password")
	for _, body := range []string{
		"{", `{"roles":{}}`, `{"administrator":true}`,
		`{"administrator":false,"roles":{"default":"owner"}}`, `{"administrator":false,"roles":{},"password":"short"}`,
	} {
		c.do("PUT", path, body, http.StatusUnprocessableEntity)
	}
	c.do("PUT", "/v1/users/none", `{"administrator":false,"roles":{}}`, http.StatusNotFound)
	c.do("DELETE", path, "", http.StatusNoContent)
	c.do("GET", path, "", http.StatusNotFound)
}

func TestProfiles(t *testing.T) {
	c, _ := newClient(t)
	create := func(name, profile string, status int) map[string]any {
		t.Helper()
		return c.do("POST", "/v1/users", fmt.Sprintf(`{"name":%q,"password":%q,%s}`, name, goodPassword, profile), status)
	}
	ada := create("ada", `"first_name":" Ada ","last_name":"Lovelace","email":"Ada@Example.com"`, http.StatusCreated)
	if ada["first_name"] != "Ada" || ada["last_name"] != "Lovelace" || ada["email"] != "ada@example.com" {
		t.Errorf("%v", ada)
	}
	if me := c.open("ADA@example.com", goodPassword).do("GET", "/v1/me", "", http.StatusOK); me["name"] != "ada" || me["first_name"] != "Ada" {
		t.Errorf("%v", me)
	}

	for field, profile := range map[string]string{
		"first_name": `"first_name":"` + strings.Repeat("a", 101) + `"`,
		"last_name":  `"last_name":"a\u0000b"`,
		"email":      `"email":"Ada <ada@example.org>"`,
	} {
		if got := problem(create("bob", profile, http.StatusUnprocessableEntity)); got != field {
			t.Errorf("want %s, got %s", field, got)
		}
	}
	if got := problem(create("bob", `"email":"ADA@example.com"`, http.StatusUnprocessableEntity)); got != "email" {
		t.Errorf("same address: got %s", got)
	}

	const path, rights = "/v1/users/ada", `{"administrator":false,"roles":{}`
	if got := c.do("PUT", path, rights+"}", http.StatusOK); got["email"] != "ada@example.com" {
		t.Errorf("a client that ignores the profile removes it: %v", got)
	}
	if got := c.do("PUT", path, rights+`,"email":""}`, http.StatusOK); got["email"] != nil || got["first_name"] != "Ada" {
		t.Errorf("%v", got)
	}
	c.do("PUT", path, rights+`,"email":"ada"}`, http.StatusUnprocessableEntity)
	c.do("POST", "/v1/session", fmt.Sprintf(`{"name":"ada@example.com","password":%q}`, goodPassword), http.StatusUnauthorized)
}

func TestAddressesCannotBeUsedToGuessMore(t *testing.T) {
	c, _ := newClient(t)
	for _, spelling := range []string{"a@b.test", "A@b.test", "a@B.test", "a@b.Test", "A@B.TEST"} {
		c.do("POST", "/v1/session", fmt.Sprintf(`{"name":%q,"password":"wrong"}`, spelling), http.StatusUnauthorized)
	}
	c.do("POST", "/v1/session", `{"name":"a@b.TEST","password":"wrong"}`, http.StatusTooManyRequests)
}

// problem returns the first field that an answer refuses.
func problem(answer map[string]any) string {
	return answer["error"].(map[string]any)["problems"].([]any)[0].(map[string]any)["path"].(string)
}

func TestAudit(t *testing.T) {
	admin, _ := newClient(t)
	ada := admin.signIn("ada", `"roles":{"*":"editor"}`)
	ada.do("POST", "/v1/workspaces/default/services", `{"name":"s","host":"old.local"}`, http.StatusCreated)
	ada.do("PUT", "/v1/workspaces/default/config?dry_run=true", "format: soaig/v1\nservices: []\n", http.StatusOK)
	ada.do("PUT", "/v1/workspaces/default/services/s", `{"name":"s","host":"new.local"}`, http.StatusOK)

	page := ada.do("GET", "/v1/audit?limit=1", "", http.StatusOK)
	entry := page["items"].([]any)[0].(map[string]any)
	if entry["author"] != "ada" || entry["action"] != "update" ||
		entry["before"].(map[string]any)["host"] != "old.local" || entry["after"].(map[string]any)["host"] != "new.local" {
		t.Errorf("%v", entry)
	}
	// The dry run is not there, and the creation of the user is not shown.
	next := ada.do("GET", fmt.Sprintf("/v1/audit?before=%v", page["next"]), "", http.StatusOK)
	if len(next["items"].([]any)) != 1 || next["next"] != nil {
		t.Errorf("%v", next)
	}
	users := admin.do("GET", "/v1/audit?kind=user&name=ada&author=admin-token", "", http.StatusOK)
	if len(users["items"].([]any)) != 1 || strings.Contains(fmt.Sprint(users), "pbkdf2") {
		t.Errorf("%v", users)
	}
	for _, query := range []string{"before=x", "before=0", "limit=x"} {
		admin.do("GET", "/v1/audit?"+query, "", http.StatusBadRequest)
	}
}

// Someone may choose the name of a workspace that others had.
func TestAuditOfANewWorkspace(t *testing.T) {
	admin, _ := newClient(t)
	const workspace = "/v1/workspaces/payments"
	create := func(host string) {
		admin.do("POST", "/v1/workspaces", `{"name":"payments"}`, http.StatusCreated)
		admin.do("POST", workspace+"/services", `{"name":"s","host":"`+host+`"}`, http.StatusCreated)
	}
	create("ledger.internal")
	admin.do("DELETE", workspace+"/services/s", "", http.StatusNoContent)
	admin.do("DELETE", workspace, "", http.StatusNoContent)
	create("new.local")

	for _, reader := range []struct {
		client client
		want   int
	}{
		{admin.signIn("ann", `"roles":{"payments":"editor"}`), 2},
		{admin.signIn("eve", `"roles":{"*":"viewer","default":"none"}`), 2},
		{admin.signIn("ada", `"roles":{"*":"viewer"}`), 6},
		{admin, 6},
	} {
		changes := reader.client.do("GET", "/v1/audit?workspace=payments", "", http.StatusOK)
		old := strings.Contains(fmt.Sprint(changes), "ledger.internal")
		if len(changes["items"].([]any)) != reader.want || old != (reader.want == 6) {
			t.Errorf("want %d changes: %v", reader.want, changes)
		}
	}
}

// A database that fails in the middle of a request gives an error, never a
// wrong answer.
func TestLostTables(t *testing.T) {
	c, s := newClient(t)
	ada := c.signIn("ada", `"roles":{}`)
	s.Close()
	ada.do("GET", "/v1/me", "", http.StatusInternalServerError)
	expires := time.Now().Add(time.Hour).Format(time.RFC3339)
	for _, request := range [][3]string{
		{"POST", "/v1/session", `{"name":"ada","password":"x"}`},
		{"GET", "/v1/users", ""},
		{"GET", "/v1/audit", ""},
		{"POST", "/v1/users", fmt.Sprintf(`{"name":"x","password":%q,"roles":{"default":"viewer"}}`, goodPassword)},
	} {
		c.do(request[0], request[1], request[2], http.StatusInternalServerError)
	}
	broken := client{t: t, handler: handler(t, brokenAccounts{}, nil), bearer: "session"}
	for _, request := range [][3]string{
		{"DELETE", "/v1/session", ""},
		{"GET", "/v1/me/tokens", ""},
		{"POST", "/v1/me/tokens", fmt.Sprintf(`{"name":"x","expires_at":%q}`, expires)},
		{"PUT", "/v1/me/password", fmt.Sprintf(`{"current":"x","new":%q}`, goodPassword)},
	} {
		broken.do(request[0], request[1], request[2], http.StatusInternalServerError)
	}
	broken.handler = handler(t, brokenAccounts{hash: password.Hash(goodPassword)}, nil)
	broken.do("POST", "/v1/session", fmt.Sprintf(`{"name":"ada","password":%q}`, goodPassword), http.StatusInternalServerError)
	broken.do("PUT", "/v1/me/password", fmt.Sprintf(`{"current":%q,"new":%q}`, goodPassword, goodPassword), http.StatusInternalServerError)
	broken.handler = handler(t, brokenAccounts{hash: formerHash}, nil)
	broken.do("POST", "/v1/session", fmt.Sprintf(`{"name":"ada","password":%q}`, goodPassword), http.StatusInternalServerError)
}

// brokenAccounts knows the session, then fails.
type brokenAccounts struct {
	adminapi.Store
	hash string
}

var errBroken = errors.New("broken")

func (brokenAccounts) Authenticate(context.Context, string, time.Duration) (store.Caller, error) {
	return store.Caller{Name: "ada", Session: true}, nil
}
func (brokenAccounts) UserFactors(context.Context, string) (store.UserFactors, error) {
	return store.UserFactors{}, nil
}
func (brokenAccounts) CloseSession(context.Context, string) error { return errBroken }
func (brokenAccounts) Tokens(context.Context, string) ([]store.Token, error) {
	return nil, errBroken
}

func (brokenAccounts) CreateToken(context.Context, string, string, store.Token) (store.Token, error) {
	return store.Token{}, errBroken
}

func (b brokenAccounts) Credentials(context.Context, string) (store.Credentials, error) {
	if b.hash == "" {
		return store.Credentials{}, errBroken
	}
	return store.Credentials{Name: "ada", PasswordHash: b.hash}, nil
}

func (brokenAccounts) RenewPasswordHash(context.Context, store.Credentials, string) error {
	return errBroken
}
func (brokenAccounts) OpenSession(context.Context, string, string, time.Time) error { return errBroken }
func (brokenAccounts) ChangePassword(context.Context, string, string, string) error {
	return errBroken
}
