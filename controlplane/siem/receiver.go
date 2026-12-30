package siem

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"
)

const (
	sourceName = "soaig"
	// timeout is short: the events of the other instances wait meanwhile.
	timeout = 10 * time.Second
)

// Receiver is the product that keeps the events. The formats are the ones of soaig.receiver,
// in the gateway.
type Receiver struct {
	url, header, token string
	encode             func([]event) ([]byte, error)
	client             *http.Client
}

// format is an envelope, and the place of the token.
type format struct {
	header, scheme string
	encode         func([]event) ([]byte, error)
}

func formats() map[string]format {
	return map[string]format{
		"json":    {"Authorization", "Bearer", func(events []event) ([]byte, error) { return json.Marshal(events) }},
		"splunk":  {"Authorization", "Splunk", forSplunk},
		"datadog": {"DD-API-KEY", "", forDatadog},
	}
}

// Settings says where the events go. Only URL is required.
type Settings struct {
	URL, Format string
	Token       string
	// Header carries the token, after the word Scheme. "none" is for the token alone.
	Header, Scheme string
}

// NewReceiver checks the settings.
func NewReceiver(s Settings) (*Receiver, error) {
	address, err := url.Parse(s.URL)
	if err != nil || address.Host == "" || address.Scheme != "https" && address.Scheme != "http" {
		return nil, errors.New("the address must be in http or https") // without it: it may hold a password
	}
	if s.Format == "" {
		s.Format = "json"
	}
	f, known := formats()[s.Format]
	if !known {
		return nil, fmt.Errorf("the format must be json, splunk or datadog, not %q", s.Format)
	}
	header := s.Header
	if header == "" {
		header = f.header
	}
	return &Receiver{url: s.URL, header: header, token: s.token(header, f.scheme), encode: f.encode, client: &http.Client{
		Timeout: timeout,
		// The token is for this address only.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Encrypted tells whether nobody on the way can read the events and the token.
func (r *Receiver) Encrypted() bool { return strings.HasPrefix(strings.ToLower(r.url), "https://") }

// token returns what goes in the header: the scheme of the format is for Authorization only.
func (s Settings) token(header, scheme string) string {
	if textproto.CanonicalMIMEHeaderKey(header) != "Authorization" {
		scheme = ""
	}
	if s.Scheme != "" {
		scheme = s.Scheme
	}
	if s.Token == "" || scheme == "" || scheme == "none" {
		return s.Token
	}
	return scheme + " " + s.Token
}

// send returns nil once the receiver accepted the events.
func (r *Receiver) send(ctx context.Context, events []event) error {
	body, err := r.encode(events)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", sourceName)
	if r.token != "" {
		request.Header.Set(r.header, r.token)
	}
	response, err := r.client.Do(request)
	if failure := (*url.Error)(nil); errors.As(err, &failure) {
		return failure.Err // without the address, where a password may be
	}
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.CopyN(io.Discard, response.Body, 1<<16) // so that the connection serves again
	if response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("the SIEM answered with the status %d", response.StatusCode)
	}
	return nil
}

// forSplunk writes objects one after the other, each with its envelope.
func forSplunk(events []event) ([]byte, error) {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	for _, e := range events {
		envelope := map[string]any{
			"time": float64(e.Time) / 1000, "source": sourceName, "sourcetype": "ocsf:soaig", "event": e,
		}
		if err := encoder.Encode(envelope); err != nil {
			return nil, err
		}
	}
	return body.Bytes(), nil
}

// forDatadog puts each event in a text, whose fields Datadog reads.
func forDatadog(events []event) ([]byte, error) {
	logs := make([]map[string]any, len(events))
	for i, e := range events {
		message, err := json.Marshal(map[string]any{"ocsf": e})
		if err != nil {
			return nil, err
		}
		logs[i] = map[string]any{"ddsource": sourceName, "service": sourceName, "timestamp": e.Time, "message": string(message)}
	}
	return json.Marshal(logs)
}
