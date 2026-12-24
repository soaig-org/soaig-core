package alerts_test

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http/httptest"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/alerts"
	"github.com/soaig-org/soaig-core/controlplane/store"
)

// mailbox is a small SMTP server. It refuses the command that is named, if any.
type mailbox struct {
	secure   *tls.Config
	implicit bool
	starttls bool
	refuse   string
	commands chan string
	received chan string
}

// open returns the server, and the settings that reach it.
func (m *mailbox) open(t *testing.T) alerts.Server {
	t.Helper()
	// The certificate of the test server of Go is for 127.0.0.1.
	web := httptest.NewUnstartedServer(nil)
	web.StartTLS()
	t.Cleanup(web.Close)
	m.secure = &tls.Config{Certificates: web.TLS.Certificates, MinVersion: tls.VersionTLS12}
	m.commands, m.received = make(chan string, 100), make(chan string, 10)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go m.serve(conn)
		}
	}()
	roots := x509.NewCertPool()
	roots.AddCert(web.Certificate())
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	return alerts.Server{Host: "127.0.0.1", Port: port, From: "soaig@example.com", Timeout: 5 * time.Second,
		TLS: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, Implicit: m.implicit}
}

func (m *mailbox) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	if m.implicit {
		conn = tls.Server(conn, m.secure)
	}
	lines := bufio.NewReader(conn)
	say := func(text string) { _, _ = io.WriteString(conn, text+"\r\n") }
	if m.refuse == "HELLO" {
		say("554 go away")
		return
	}
	say("220 ready")
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			return
		}
		command, _, _ := strings.Cut(strings.TrimSpace(line), " ")
		m.commands <- strings.TrimSpace(line)
		if command == m.refuse {
			say("550 refused")
			continue
		}
		switch command {
		case "EHLO":
			if m.starttls {
				say("250-hello\r\n250-STARTTLS\r\n250 AUTH PLAIN")
			} else {
				say("250-hello\r\n250 AUTH PLAIN")
			}
		case "STARTTLS":
			say("220 go")
			conn = tls.Server(conn, m.secure)
			lines = bufio.NewReader(conn)
		case "AUTH":
			say("235 welcome")
		case "DATA":
			say("354 write")
			var text strings.Builder
			for line != ".\r\n" {
				if line, err = lines.ReadString('\n'); err != nil {
					return
				}
				text.WriteString(strings.Replace(line, "..", ".", 1))
			}
			if m.refuse == "." {
				say("550 refused")
				continue
			}
			m.received <- strings.TrimSuffix(text.String(), ".\r\n")
			say("250 kept")
		default:
			say("250 ok")
		}
	}
}

var anEmail = store.Email{
	ID: 7, Recipient: "ann@example.com", Subject: "[Soaig] é", Body: "One.\n.\nÉté\n", CreatedAt: time.UnixMilli(1000).UTC(),
}

func TestSend(t *testing.T) {
	for name, m := range map[string]*mailbox{"starttls": {starttls: true}, "implicit": {implicit: true}, "plain": {}} {
		t.Run(name, func(t *testing.T) {
			s := m.open(t)
			s.Plain = name == "plain"
			if !s.Plain {
				s.Username, s.Password = "soaig", t.Name()
			}
			if err := s.Send(t.Context(), anEmail); err != nil {
				t.Fatal(err)
			}
			message, err := mail.ReadMessage(strings.NewReader(<-m.received))
			if err != nil {
				t.Fatal(err)
			}
			subject, _ := new(mime.WordDecoder).DecodeHeader(message.Header.Get("Subject"))
			body, _ := io.ReadAll(quotedprintable.NewReader(message.Body))
			if subject != anEmail.Subject || strings.ReplaceAll(string(body), "\r\n", "\n") != anEmail.Body {
				t.Errorf("%q, %q", subject, body)
			}
			if message.Header.Get("To") != "ann@example.com" || message.Header.Get("From") != `"Soaig" <soaig@example.com>` ||
				message.Header.Get("Message-Id") != "<7.1000.soaig@example.com>" {
				t.Errorf("%v", message.Header)
			}
		})
	}
}

func TestRefusedEmails(t *testing.T) {
	for _, refused := range []string{"HELLO", "STARTTLS", "AUTH", "MAIL", "RCPT", "DATA", "."} {
		m := &mailbox{starttls: true, refuse: refused}
		s := m.open(t)
		s.Username, s.Password = "soaig", t.Name()
		if err := s.Send(t.Context(), anEmail); err == nil {
			t.Errorf("%s: no error", refused)
		}
	}
	if err := (alerts.Server{Host: "127.0.0.1", Port: "1", Timeout: time.Second}).Send(t.Context(), anEmail); err == nil {
		t.Error("no error without server")
	}
}

// Somebody between Soaig and the server may hide that it knows TLS.
func TestNothingIsSentWithoutTLS(t *testing.T) {
	m := &mailbox{}
	s := m.open(t)
	s.Username, s.Password = "soaig", t.Name()
	if err := s.Send(t.Context(), anEmail); err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Errorf("got %v", err)
	}
	close(m.commands)
	for command := range m.commands {
		if !strings.HasPrefix(command, "EHLO") {
			t.Errorf("%q was sent in clear", command)
		}
	}
	unknown := (&mailbox{starttls: true}).open(t)
	unknown.TLS = nil
	if err := unknown.Send(t.Context(), anEmail); err == nil {
		t.Error("an unknown certificate is accepted")
	}
}

func TestValidAddress(t *testing.T) {
	for address, want := range map[string]bool{
		"ann@example.com": true, "ann+soaig@example.com": true, "": false, "ann": false, "Ann <ann@example.com>": false,
		"ann@example.com, bob@example.com": false, "ann@example.com\r\nBcc: bob@example.com": false, "é@example.com": false,
		`"a b"@example.com`: false, strings.Repeat("a", 250) + "@example.com": false,
	} {
		if alerts.ValidAddress(address) != want {
			t.Errorf("%q: got %v", address, !want)
		}
	}
}
