package syncserver

import "time"

// SetRetryListen makes the tests of a lost database fast.
func (s *Server) SetRetryListen(d time.Duration) { s.retryListen = d }

// SetRefreshPeriod makes the tests of periodic work fast.
func (s *Server) SetRefreshPeriod(d time.Duration) { s.refreshPeriod = d }

// WaitForSnapshot returns once the server has read a first snapshot.
func (s *Server) WaitForSnapshot() {
	for {
		latest, changed := s.current()
		if latest != nil {
			return
		}
		<-changed
	}
}
