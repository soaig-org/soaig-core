package monitoring_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/monitoring"
	"github.com/soaig-org/soaig-core/controlplane/store"
)

type recorder struct{ passes [][]store.FoundProblem }

func (r *recorder) SaveProblems(_ context.Context, found []store.FoundProblem) error {
	r.passes = append(r.passes, found)
	return nil
}

// A look that fails must not close the problems.
func TestMonitorSkipsWhatItCannotSee(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		looks, saved := 0, &recorder{}
		m := monitoring.Monitor{Store: saved, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			Observe: func(context.Context) (monitoring.Observation, error) {
				if looks++; looks == 1 {
					return monitoring.Observation{}, errors.New("broken")
				}
				return monitoring.Observation{RefusedGateways: []string{"old"}}, nil
			}}
		ctx, stop := context.WithTimeout(t.Context(), 25*time.Second)
		defer stop()
		m.Run(ctx)
		if looks != 2 || len(saved.passes) != 1 || saved.passes[0][0].Kind != monitoring.GatewayRefused {
			t.Errorf("%d looks, %+v", looks, saved.passes)
		}
	})
}

func TestSignals(t *testing.T) {
	clock := now
	s := monitoring.NewSignals(func() time.Time { return clock })
	s.WrongPassword()
	s.GatewayRefused("b")
	clock = clock.Add(3 * time.Minute)
	s.WrongPassword()
	s.GatewayRefused("a")
	if passwords, gateways := s.Recent(); passwords != 2 || !slices.Equal(gateways, []string{"a", "b"}) {
		t.Errorf("%d, %v", passwords, gateways)
	}
	clock = clock.Add(3 * time.Minute)
	if passwords, gateways := s.Recent(); passwords != 1 || !slices.Equal(gateways, []string{"a"}) {
		t.Errorf("%d, %v", passwords, gateways)
	}
	for i := range 200 {
		s.GatewayRefused(fmt.Sprint("g", i))
	}
	if _, gateways := s.Recent(); len(gateways) != 100 {
		t.Errorf("%d gateways", len(gateways))
	}
}

func TestWithoutSignals(t *testing.T) {
	var s *monitoring.Signals
	s.WrongPassword()
	s.GatewayRefused("a")
	if passwords, gateways := s.Recent(); passwords != 0 || gateways != nil {
		t.Errorf("%d, %v", passwords, gateways)
	}
}
