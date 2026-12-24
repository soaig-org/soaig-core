//go:build integration

package chaos

import (
	"io"
	"net"
	"sync"
	"time"
)

// link relays the connections of the gateways to a server, and can degrade them.
type link struct {
	server string

	mu    sync.Mutex
	open  map[net.Conn]bool
	delay time.Duration
	// gate is closed when the link lets bytes pass.
	gate chan struct{}
}

func newLink(listen, server string) (*link, error) {
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, err
	}
	l := &link{server: server, open: map[net.Conn]bool{}, gate: make(chan struct{})}
	close(l.gate)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go l.relay(conn)
		}
	}()
	return l, nil
}

func (l *link) relay(client net.Conn) {
	l.track(client, true)
	defer l.track(client, false)
	server, err := net.DialTimeout("tcp", l.server, time.Second)
	if err != nil {
		return
	}
	l.track(server, true)
	defer l.track(server, false)
	done := make(chan struct{}, 2)
	for _, way := range [][2]net.Conn{{client, server}, {server, client}} {
		go func() {
			l.copy(way[1], way[0])
			done <- struct{}{}
		}()
	}
	<-done
}

func (l *link) track(conn net.Conn, open bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if open {
		l.open[conn] = true
		return
	}
	delete(l.open, conn)
	_ = conn.Close()
}

func (l *link) copy(to io.Writer, from io.Reader) {
	buffer := make([]byte, 32<<10)
	for {
		n, err := from.Read(buffer)
		if err != nil {
			return
		}
		l.mu.Lock()
		gate, delay := l.gate, l.delay
		l.mu.Unlock()
		<-gate
		time.Sleep(delay)
		if _, err := to.Write(buffer[:n]); err != nil {
			return
		}
	}
}

// block keeps every byte, as a network that loses all its packets does.
func (l *link) block() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.gate = make(chan struct{})
}

func (l *link) unblock() {
	l.mu.Lock()
	defer l.mu.Unlock()
	close(l.gate)
}

func (l *link) slow(delay time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.delay = delay
}

// cut ends the open connections. New ones are accepted.
func (l *link) cut() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for conn := range l.open {
		_ = conn.Close()
	}
}
