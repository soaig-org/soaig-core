package alerts

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// Server is where the emails leave from.
type Server struct {
	Host, Port string
	From       string
	// Username is empty when the server asks for none.
	Username, Password string
	// Implicit is true when the server expects TLS from the first byte.
	Implicit bool
	// Plain accepts a server without TLS. The configuration refuses a password with it.
	Plain bool
	// TLS is nil, except in the tests.
	TLS *tls.Config
	// Timeout limits a whole conversation.
	Timeout time.Duration
}

// Send gives one email to the server.
func (s Server) Send(ctx context.Context, email store.Email) error {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	client, err := s.connect(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()
	if s.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", s.Username, s.Password, s.Host)); err != nil {
			return err
		}
	}
	if err := client.Mail(s.From); err != nil {
		return err
	}
	if err := client.Rcpt(email.Recipient); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(s.message(email))); err != nil {
		return err
	}
	if err := w.Close(); err != nil { // the server accepts the email here
		return err
	}
	_ = client.Quit()
	return nil
}

func (s Server) connect(ctx context.Context) (*smtp.Client, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(s.Host, s.Port))
	if err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	secure := s.TLS.Clone()
	if secure == nil {
		secure = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	secure.ServerName = s.Host
	if s.Implicit {
		conn = tls.Client(conn, secure)
	}
	client, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if s.Implicit || s.Plain {
		return client, nil
	}
	// A server, or somebody in between, that does not offer TLS receives nothing.
	if offered, _ := client.Extension("STARTTLS"); !offered {
		err = errors.New("the server does not offer TLS")
	} else {
		err = client.StartTLS(secure)
	}
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	return client, nil
}

// message builds the headers and the text. An email that is sent twice keeps its
// identifier, so that the mailbox may show it once.
func (s Server) message(email store.Email) string {
	domain := s.From[strings.LastIndex(s.From, "@")+1:]
	var text strings.Builder
	for _, header := range [][2]string{
		{"From", (&mail.Address{Name: "Soaig", Address: s.From}).String()},
		{"To", email.Recipient},
		{"Subject", mime.QEncoding.Encode("utf-8", email.Subject)},
		{"Date", email.CreatedAt.Format(time.RFC1123Z)},
		{"Message-ID", fmt.Sprintf("<%d.%d.soaig@%s>", email.ID, email.CreatedAt.UnixMilli(), domain)},
		{"Auto-Submitted", "auto-generated"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "quoted-printable"},
	} {
		text.WriteString(header[0] + ": " + header[1] + "\r\n")
	}
	text.WriteString("\r\n")
	body := quotedprintable.NewWriter(&text)
	_, _ = body.Write([]byte(email.Body)) // a strings.Builder never fails
	_ = body.Close()
	return text.String()
}

// ValidAddress tells whether this is one plain address, that is safe in a header.
func ValidAddress(address string) bool {
	parsed, err := mail.ParseAddress(address)
	return err == nil && parsed.Name == "" && parsed.Address == address && len(address) <= 254 &&
		!strings.ContainsFunc(address, func(r rune) bool { return r <= ' ' || r > '~' || strings.ContainsRune(`"<>,;`, r) })
}
