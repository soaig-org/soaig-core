package store

import "context"

// SafeDefaults tells whether the installation was created with the safe defaults, and not
// updated from a version that did not have them.
func (s *Store) SafeDefaults(ctx context.Context) (bool, error) {
	var safe bool
	err := s.pool.QueryRow(ctx, "SELECT safe_defaults FROM installation").Scan(&safe)
	return safe, err
}
