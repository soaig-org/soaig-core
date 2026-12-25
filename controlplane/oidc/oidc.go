// Package oidc signs people in with an OpenID Connect provider, such as the
// directory of a company. The control plane keeps no state meanwhile: any of its
// instances can finish what another one began.
package oidc

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	requestTimeout = 10 * time.Second
	// How long a person has to sign in at the provider.
	signInDuration = 10 * time.Minute
	maxTextLength  = 254
	groupsScope    = "groups"
)

// ErrExpired is returned when the person took too long, or when the state was not
// made by this control plane.
var ErrExpired = errors.New("the sign in expired")

// Config is how the provider knows the control plane.
type Config struct {
	Issuer, ClientID, ClientSecret string
	// RedirectURL is where the provider sends the person back.
	RedirectURL string
	// GroupsClaim is the field of the identity token that lists the groups.
	GroupsClaim string
	// Secret protects the state. Every instance must have the same.
	Secret string
}

// Person is who the provider recognized.
type Person struct {
	// Subject never changes, and is unique among all providers.
	Subject string
	// Name is for people to read.
	Name string
	// What the provider tells about the person, empty when it does not.
	FirstName, LastName, Email string
	// EmailDenied is true when the provider says that nobody checked the address. Many say nothing.
	EmailDenied bool
	Groups      []string
}

// Client talks to one provider.
type Client struct {
	config Config
	sealer sealer
	http   *http.Client

	provider atomic.Pointer[oidc.Provider]
}

// New returns a client. It reads the settings of the provider at the first sign
// in: the control plane starts even when the provider does not answer.
func New(config Config) *Client {
	return &Client{config: config, sealer: newSealer(config.Secret), http: &http.Client{Timeout: requestTimeout}}
}

// discover reads the settings of the provider, until it succeeds once. People who
// sign in meanwhile each ask for them, rather than wait for one another.
func (c *Client) discover(ctx context.Context) (*oidc.Provider, error) {
	if provider := c.provider.Load(); provider != nil {
		return provider, nil
	}
	provider, err := oidc.NewProvider(ctx, c.config.Issuer)
	if err != nil {
		return nil, fmt.Errorf("reading the settings of the provider: %w", err)
	}
	c.provider.Store(provider)
	return provider, nil
}

func (c *Client) oauth(provider *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID: c.config.ClientID, ClientSecret: c.config.ClientSecret, RedirectURL: c.config.RedirectURL,
		Endpoint: provider.Endpoint(), Scopes: scopes(provider),
	}
}

// scopes asks for the groups only from a provider that knows this scope: some
// send the groups without it, and refuse it.
func scopes(provider *oidc.Provider) []string {
	list := []string{oidc.ScopeOpenID, "profile", "email"}
	var settings struct {
		Supported []string `json:"scopes_supported"`
	}
	if provider.Claims(&settings) == nil && slices.Contains(settings.Supported, groupsScope) {
		list = append(list, groupsScope)
	}
	return list
}

// Begin returns the address of the provider where the person signs in. challenge
// comes back from Finish.
func (c *Client) Begin(ctx context.Context, challenge string, now time.Time) (string, error) {
	provider, err := c.discover(oidc.ClientContext(ctx, c.http))
	if err != nil {
		return "", err
	}
	pending := signIn{Challenge: challenge, Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier(), ExpiresAt: now.Add(signInDuration)}
	return c.oauth(provider).AuthCodeURL(c.sealer.seal(pending), oidc.Nonce(pending.Nonce), oauth2.S256ChallengeOption(pending.Verifier)), nil
}

// Finish checks what the provider sent back, and returns the person and the
// challenge given to Begin.
func (c *Client) Finish(ctx context.Context, answer url.Values, now time.Time) (Person, string, error) {
	pending, ok := c.sealer.open(answer.Get("state"))
	if !ok || now.After(pending.ExpiresAt) {
		return Person{}, "", ErrExpired
	}
	if refusal := answer.Get("error"); refusal != "" {
		return Person{}, "", fmt.Errorf("the provider answered %q: %q", refusal, answer.Get("error_description"))
	}
	ctx = oidc.ClientContext(ctx, c.http)
	provider, err := c.discover(ctx)
	if err != nil {
		return Person{}, "", err
	}
	tokens, err := c.oauth(provider).Exchange(ctx, answer.Get("code"), oauth2.VerifierOption(pending.Verifier))
	if err != nil {
		return Person{}, "", fmt.Errorf("exchanging the code: %w", err)
	}
	raw, _ := tokens.Extra("id_token").(string)
	token, err := provider.Verifier(&oidc.Config{ClientID: c.config.ClientID, Now: func() time.Time { return now }}).Verify(ctx, raw)
	if err != nil {
		return Person{}, "", fmt.Errorf("checking the identity token: %w", err)
	}
	if token.Nonce != pending.Nonce {
		return Person{}, "", errors.New("the identity token belongs to another sign in")
	}
	person, err := c.person(token)
	return person, pending.Challenge, err
}

func (c *Client) person(token *oidc.IDToken) (Person, error) {
	claims := map[string]any{}
	if err := token.Claims(&claims); err != nil {
		return Person{}, fmt.Errorf("reading the identity token: %w", err)
	}
	return Person{
		Subject:   token.Issuer + " " + token.Subject,
		Name:      name(claims, token.Subject),
		FirstName: text(claims["given_name"]),
		LastName:  text(claims["family_name"]),
		Email:     text(claims["email"]),
		// Some providers send a text.
		EmailDenied: claims["email_verified"] == false || claims["email_verified"] == "false",
		Groups:      texts(claims[c.config.GroupsClaim]),
	}, nil
}

// name chooses what people call this person.
func name(claims map[string]any, subject string) string {
	for _, claim := range []string{"preferred_username", "email"} {
		if value := text(claims[claim]); value != "" {
			return value
		}
	}
	return subject
}

// text reads a value to show to people. One that is too long, or that has control
// characters, is as good as absent.
func text(claim any) string {
	value, _ := claim.(string)
	if len(value) > maxTextLength || strings.ContainsFunc(value, unicode.IsControl) {
		return ""
	}
	return value
}

// texts reads a list, or a lone value as some providers send it.
func texts(claim any) []string {
	switch value := claim.(type) {
	case string:
		return []string{value}
	case []any:
		var list []string
		for _, item := range value {
			if text, ok := item.(string); ok {
				list = append(list, text)
			}
		}
		return list
	default:
		return nil
	}
}
