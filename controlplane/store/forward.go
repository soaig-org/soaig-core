package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	// maxForwarded is how many events of each sort leave together.
	maxForwarded = 200
	// forwardRetention is how long the events wait for a SIEM that is down.
	forwardRetention = 7 * 24 * time.Hour
)

// SignIn is a person who opened a session of the portal.
type SignIn struct {
	ID int64
	At time.Time
	// User is empty when nobody has the name that was typed.
	User string
	// Method is "password" or "oidc".
	Method string
	Client string
}

// ProblemChange is the opening or the end of a problem.
type ProblemChange struct {
	ProblemEvent
	Closed bool
}

// Forwarded is what a SIEM does not know yet, the oldest first.
type Forwarded struct {
	// Audit has neither Before nor After, which hold the configuration.
	Audit    []AuditEntry
	Problems []ProblemChange
	SignIns  []SignIn
}

func (f Forwarded) full() bool {
	return len(f.Audit) == maxForwarded || len(f.Problems) == maxForwarded || len(f.SignIns) == maxForwarded
}

func (f Forwarded) empty() bool {
	return len(f.Audit)+len(f.Problems)+len(f.SignIns) == 0
}

// forwardCursor is the last audit entry and the last event of a problem that were sent.
type forwardCursor struct{ Audit, Problem int64 }

// AddSignIn keeps a sign in until it is forwarded.
func (s *Store) AddSignIn(ctx context.Context, in SignIn) error {
	_, err := s.pool.Exec(ctx, "INSERT INTO sign_ins (at, user_name, method, client) VALUES ($1, $2, $3, $4)",
		in.At, in.User, in.Method, in.Client)
	return err
}

// Forward gives to send what happened since the last call that succeeded, and returns true
// when there is more. What send refuses comes back the next time. With several instances,
// only one sends at a time. The first call ever only remembers where the logs end.
func (s *Store) Forward(ctx context.Context, send func(context.Context, Forwarded) error) (more bool, err error) {
	end, err := s.settledAudit(ctx)
	if err != nil {
		return false, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var alone bool
		if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1)", forwardLock).Scan(&alone); err != nil || !alone {
			return err
		}
		sent, err := readForwardCursor(ctx, tx)
		if errors.Is(err, ErrNotFound) {
			return startForwarding(ctx, tx, end)
		}
		if err != nil {
			return err
		}
		waiting, err := waitingSince(ctx, tx, sent, end)
		if err != nil || waiting.empty() {
			return err
		}
		if err := send(ctx, waiting); err != nil {
			return err
		}
		more = waiting.full()
		return forget(ctx, tx, sent, waiting)
	})
	return more && err == nil, err
}

func readForwardCursor(ctx context.Context, q querier) (forwardCursor, error) {
	rows, err := q.Query(ctx, "SELECT audit, problem FROM forward_cursor")
	if err != nil {
		return forwardCursor{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[forwardCursor]))
}

func startForwarding(ctx context.Context, tx pgx.Tx, end int64) error {
	last, err := lastProblemEvent(ctx, tx)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO forward_cursor VALUES ($1, $2)", end, last)
	return err
}

// settledAudit returns an entry of the audit log before which none can appear any more. The
// entries are numbered when they are written, and visible later, when their transaction ends:
// one could slip behind the cursor.
func (s *Store) settledAudit(ctx context.Context) (int64, error) {
	var end, sent int64
	err := s.pool.QueryRow(ctx, `SELECT coalesce((SELECT max(id) FROM audit_log), 0),
		coalesce((SELECT max(audit) FROM forward_cursor), 0)`).Scan(&end, &sent)
	if err != nil || end <= sent {
		return end, err
	}
	return end, pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Waits for the writes that have begun. The others wait too: not for long.
		if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '2s'"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "LOCK TABLE audit_log IN SHARE MODE")
		return err
	})
}

func waitingSince(ctx context.Context, tx pgx.Tx, sent forwardCursor, end int64) (Forwarded, error) {
	var f Forwarded
	oldest := time.Now().Add(-forwardRetention)
	rows, err := tx.Query(ctx, `SELECT id, at, author, action, workspace, kind, name, NULL::jsonb, NULL::jsonb FROM audit_log
		WHERE id > $1 AND id <= $2 AND at >= $3 ORDER BY id LIMIT $4`, sent.Audit, end, oldest, maxForwarded)
	if err != nil {
		return f, err
	}
	if f.Audit, err = pgx.CollectRows(rows, pgx.RowToStructByPos[AuditEntry]); err != nil {
		return f, err
	}
	if f.Problems, err = problemChanges(ctx, tx, eventRange{sent.Problem, oldest, maxForwarded}); err != nil {
		return f, err
	}
	rows, err = tx.Query(ctx, "SELECT id, at, user_name, method, client FROM sign_ins WHERE at >= $1 ORDER BY id LIMIT $2", oldest, maxForwarded)
	if err != nil {
		return f, err
	}
	f.SignIns, err = pgx.CollectRows(rows, pgx.RowToStructByPos[SignIn])
	return f, err
}

// problemChanges lists the openings and the ends together, in their order.
func problemChanges(ctx context.Context, tx pgx.Tx, r eventRange) ([]ProblemChange, error) {
	var list []ProblemChange
	for _, closed := range []bool{false, true} {
		events, err := queryProblemEvents(ctx, tx, closed, r)
		if err != nil {
			return nil, err
		}
		for _, event := range events {
			list = append(list, ProblemChange{event, closed})
		}
	}
	slices.SortFunc(list, func(a, b ProblemChange) int { return int(a.Sequence - b.Sequence) })
	return list[:min(len(list), r.limit)], nil
}

// forget moves the cursor after what was sent.
func forget(ctx context.Context, tx pgx.Tx, sent forwardCursor, f Forwarded) error {
	if len(f.Audit) > 0 {
		sent.Audit = f.Audit[len(f.Audit)-1].ID
	}
	if len(f.Problems) > 0 {
		sent.Problem = f.Problems[len(f.Problems)-1].Sequence
	}
	ids := make([]int64, len(f.SignIns))
	for i, in := range f.SignIns {
		ids[i] = in.ID
	}
	batch := &pgx.Batch{}
	batch.Queue("UPDATE forward_cursor SET audit = $1, problem = $2", sent.Audit, sent.Problem)
	batch.Queue("DELETE FROM sign_ins WHERE id = ANY($1) OR at < now() - $2::interval", ids, forwardRetention)
	return tx.SendBatch(ctx, batch).Close()
}
