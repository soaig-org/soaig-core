// Package alerts sends the problems by email: one when they begin, one when they end. The
// texts come from the monitoring, which never repeats what a client of the gateways wrote.
package alerts

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// period is shorter than the one of the monitoring: an email leaves soon after its problem.
const period = 5 * time.Second

// Store keeps what is to be sent.
type Store interface {
	WriteEmails(context.Context, func(store.News) []store.Email) error
	TakeEmail(context.Context) (store.Email, error)
	DeleteEmail(ctx context.Context, id int64) error
}

// Sender writes the emails and gives them to the server.
type Sender struct {
	Store Store
	// Send gives one email to the server.
	Send func(context.Context, store.Email) error
	// Portal is the address of the portal, for the links. Empty when it is not known.
	Portal string
	Logger *slog.Logger
}

// Run works until ctx ends.
func (s Sender) Run(ctx context.Context) {
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.pass(ctx); err != nil && ctx.Err() == nil {
				s.Logger.Error("cannot send the alerts by email, they are tried again later", "error", err)
			}
		}
	}
}

// pass stops at the first failure: the server is probably down. The email that failed
// comes back later, and the next pass begins with another one.
func (s Sender) pass(ctx context.Context) error {
	write := func(news store.News) []store.Email { return Write(news, s.Portal) }
	if err := s.Store.WriteEmails(ctx, write); err != nil {
		return err
	}
	for {
		email, err := s.Store.TakeEmail(ctx)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.Send(ctx, email); err != nil {
			return err
		}
		if err := s.Store.DeleteEmail(ctx, email.ID); err != nil {
			return err
		}
	}
}
