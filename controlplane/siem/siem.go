// Package siem sends to the product of a security team what only the control plane sees: who
// signs in, who changes something, and the problems. The gateways send their own events, with
// the plugin siem.
package siem

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

const (
	period = 5 * time.Second
	// maxPeriod is how long a SIEM that is down is left alone, at most.
	maxPeriod = time.Minute
	// maxFailures is how many failed sign ins wait. Anybody can cause them: they never go
	// to the database.
	maxFailures = 1000
)

// SignIns remembers who signs in until the SIEM knows it. Nil forgets everything.
type SignIns struct {
	Store interface {
		AddSignIn(context.Context, store.SignIn) error
	}
	Logger *slog.Logger

	mutex  sync.Mutex
	failed []event
	lost   int
}

// Succeeded keeps a sign in. A failure to do so refuses nobody.
func (s *SignIns) Succeeded(ctx context.Context, in store.SignIn) {
	if s == nil {
		return
	}
	if err := s.Store.AddSignIn(ctx, in); err != nil {
		s.Logger.ErrorContext(ctx, "a sign in will be missing in the SIEM", "user", in.User, "error", err)
	}
}

// Failed keeps an attempt, with why it failed.
func (s *SignIns) Failed(in store.SignIn, reason string) {
	if s == nil {
		return
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if len(s.failed) == maxFailures {
		s.lost++
		return
	}
	s.failed = append(s.failed, ofSignIn(in, reason))
}

// failures returns those that wait, and how many were lost since the last call.
func (s *SignIns) failures() ([]event, int) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	lost := s.lost
	s.lost = 0
	return s.failed[:len(s.failed):len(s.failed)], lost
}

func (s *SignIns) forget(count int) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.failed = append([]event(nil), s.failed[count:]...)
}

// Sender gives the events to the SIEM.
type Sender struct {
	Store interface {
		Forward(context.Context, func(context.Context, store.Forwarded) error) (bool, error)
	}
	SignIns  *SignIns
	Receiver *Receiver
	Logger   *slog.Logger
}

// Run works until ctx ends.
func (s Sender) Run(ctx context.Context) {
	wait := period
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		err := s.Pass(ctx)
		if err == nil {
			wait = period
			continue
		}
		wait = min(2*wait, maxPeriod)
		if ctx.Err() == nil {
			s.Logger.Error("cannot send the events to the SIEM, they are tried again later", "error", err)
		}
	}
}

// Pass sends everything that waits.
func (s Sender) Pass(ctx context.Context) error {
	failed, lost := s.SignIns.failures()
	if lost > 0 {
		s.Logger.Warn("failed sign ins will be missing in the SIEM, too many were waiting", "count", lost)
	}
	if len(failed) > 0 {
		if err := s.Receiver.send(ctx, failed); err != nil {
			return err
		}
		s.SignIns.forget(len(failed))
	}
	send := func(ctx context.Context, f store.Forwarded) error { return s.Receiver.send(ctx, ofForwarded(f)) }
	for {
		if more, err := s.Store.Forward(ctx, send); err != nil || !more {
			return err
		}
	}
}
