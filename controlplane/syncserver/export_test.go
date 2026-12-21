package syncserver

import "time"

// SetRetryListen makes the tests of a lost database fast.
func (s *Server) SetRetryListen(d time.Duration) { s.retryListen = d }
