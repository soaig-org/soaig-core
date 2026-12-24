package monitoring

import (
	"maps"
	"slices"
	"sync"
	"time"
)

const (
	// signalWindow is how long a signal counts.
	signalWindow = 5 * time.Minute
	// Whoever holds many valid certificates cannot fill the memory.
	maxRefusedGateways = 100
)

// Signals remembers what only the control plane sees, for a few minutes. Nil forgets
// everything: without monitoring, nobody reads them.
type Signals struct {
	now func() time.Time

	mutex sync.Mutex
	// passwords counts by minute, so that its size does not depend on the attempts.
	passwords map[time.Time]int
	refused   map[string]time.Time
}

// NewSignals returns an empty memory.
func NewSignals(now func() time.Time) *Signals {
	return &Signals{now: now, passwords: map[time.Time]int{}, refused: map[string]time.Time{}}
}

// WrongPassword notes a failed attempt. The name that was tried is not kept: anybody may
// write anything there.
func (s *Signals) WrongPassword() {
	if s == nil {
		return
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.forget()
	s.passwords[s.now().Truncate(time.Minute)]++
}

// GatewayRefused notes a gateway whose name is proved, and that may not connect.
func (s *Signals) GatewayRefused(name string) {
	if s == nil {
		return
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.forget()
	if _, known := s.refused[name]; known || len(s.refused) < maxRefusedGateways {
		s.refused[name] = s.now()
	}
}

// Recent returns the number of wrong passwords, and the refused gateways by name.
func (s *Signals) Recent() (passwords int, gateways []string) {
	if s == nil {
		return 0, nil
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.forget()
	for _, count := range s.passwords {
		passwords += count
	}
	return passwords, slices.Sorted(maps.Keys(s.refused))
}

func (s *Signals) forget() {
	oldest := s.now().Add(-signalWindow)
	maps.DeleteFunc(s.passwords, func(minute time.Time, _ int) bool { return minute.Before(oldest) })
	maps.DeleteFunc(s.refused, func(_ string, at time.Time) bool { return at.Before(oldest) })
}
