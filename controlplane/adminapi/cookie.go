package adminapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strings"
	"time"
)

const (
	// cookieScheme precedes, in Authorization, the key of a session that a cookie keeps.
	cookieScheme = "Session"
	cookiePrefix = "soaig_session_"
	cookiePath   = "/v1/"
)

// keepInCookie cuts the token of a request in two halves, that mean nothing alone. A browser
// keeps one in a cookie that no script reads, and the portal keeps the other one, the key. A
// script that runs in the page cannot take the token away, another site cannot use the
// cookie, and neither can another service of the same host, that receives it.
func (s *server) keepInCookie(w http.ResponseWriter, r *http.Request) error {
	token, c := tokenOf(r), callerOf(r)
	key := make([]byte, len(token))
	_, _ = rand.Read(key) // never fails since Go 1.24
	maxAge := 0           // until the browser closes
	if c.isUser() {
		maxAge = max(1, int(c.ExpiresAt.Sub(s.Now())/time.Second))
	}
	s.setCookie(w, r, key, base64.RawURLEncoding.EncodeToString(xor([]byte(token), key)), maxAge)
	w.Header().Set("Cache-Control", "no-store")
	reply(w, http.StatusOK, map[string]string{"key": base64.RawURLEncoding.EncodeToString(key)})
	return nil
}

// forgetCookie removes the half that the browser keeps, if any.
func (s *server) forgetCookie(w http.ResponseWriter, r *http.Request) {
	if key := keyOf(r); key != nil {
		s.setCookie(w, r, key, "", -1)
	}
}

// setCookie also believes the browser, that tells in Origin whether it came in HTTPS: the
// proxy in front may not be known here.
func (s *server) setCookie(w http.ResponseWriter, r *http.Request, key []byte, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- a browser refuses a secure cookie in HTTP, that still works
		Name: cookieName(key), Value: value, Path: cookiePath, MaxAge: maxAge, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: s.isHTTPS(r) || strings.HasPrefix(r.Header.Get("Origin"), "https://"),
	})
}

// cookieName is different for each key: every tab has its session.
func cookieName(key []byte) string {
	sum := sha256.Sum256(key)
	return cookiePrefix + hex.EncodeToString(sum[:8])
}

// tokenOf returns the token of a request, empty without any.
func tokenOf(r *http.Request) string {
	if scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " "); strings.EqualFold(scheme, "Bearer") {
		return token
	}
	key := keyOf(r)
	if key == nil {
		return ""
	}
	cookie, err := r.Cookie(cookieName(key))
	if err != nil {
		return ""
	}
	half, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil || len(half) != len(key) {
		return ""
	}
	return string(xor(half, key))
}

// keyOf returns the half that the portal sends, nil without any.
func keyOf(r *http.Request) []byte {
	scheme, encoded, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	key, err := base64.RawURLEncoding.DecodeString(encoded)
	if !strings.EqualFold(scheme, cookieScheme) || err != nil || len(key) == 0 {
		return nil
	}
	return key
}

func xor(a, b []byte) []byte {
	mixed := make([]byte, len(a))
	for i := range a {
		mixed[i] = a[i] ^ b[i]
	}
	return mixed
}
