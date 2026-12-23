package main

import (
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
)

var tokens atomic.Int64

// token speaks like the token address of an OAuth 2.0 server. The token tells what
// the gateway sent: identifier, secret, scopes and number of tokens given so far.
func token(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(body))
	id, secret := form.Get("client_id"), form.Get("client_secret")
	if user, password, found := r.BasicAuth(); found {
		id, _ = url.QueryUnescape(user)
		secret, _ = url.QueryUnescape(password)
	}
	if form.Get("grant_type") != "client_credentials" || id == "" || secret == "" {
		w.WriteHeader(http.StatusUnauthorized)
		sendDocument(w, object{"error": "invalid_client"})
		return
	}
	scopes := strings.ReplaceAll(form.Get("scope"), " ", "+")
	value := strings.Join([]string{id, secret, scopes, strconv.FormatInt(tokens.Add(1), 10)}, ":")
	sendDocument(w, object{"access_token": value, "token_type": "Bearer", "expires_in": 3600})
}
