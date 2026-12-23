package app

import (
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/alerts"
)

const (
	smtpTimeout = 30 * time.Second
	// submissions is the port where a server expects TLS from the first byte.
	submissions = "465"
)

// smtpFromEnv returns nil without SOAIG_SMTP_SERVER.
func smtpFromEnv(getenv func(string) string, or func(name, fallback string) string) (*alerts.Server, error) {
	address := getenv("SOAIG_SMTP_SERVER")
	if address == "" {
		return nil, nil
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || port == "" {
		return nil, fmt.Errorf("SOAIG_SMTP_SERVER: %q is not a host and a port, such as smtp.example.com:587", address)
	}
	secure, err := onOrOff("SOAIG_SMTP_TLS", "on", or)
	if err != nil {
		return nil, err
	}
	s := &alerts.Server{
		Host: host, Port: port, From: getenv("SOAIG_SMTP_FROM"), Plain: !secure, Implicit: secure && port == submissions, Timeout: smtpTimeout,
		Username: getenv("SOAIG_SMTP_USERNAME"), Password: getenv("SOAIG_SMTP_PASSWORD"),
	}
	if !alerts.ValidAddress(s.From) {
		return nil, errors.New("SOAIG_SMTP_FROM must be the address that sends the emails, such as soaig@example.com")
	}
	if (s.Username == "") != (s.Password == "") {
		return nil, errors.New("SOAIG_SMTP_USERNAME and SOAIG_SMTP_PASSWORD go together")
	}
	if s.Plain && s.Password != "" {
		return nil, errors.New("SOAIG_SMTP_TLS=off would send SOAIG_SMTP_PASSWORD in clear")
	}
	return s, nil
}
