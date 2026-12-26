package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	// An instance of the control plane may see what the others do not: a problem that
	// one pass did not find is not over yet.
	unconfirmedRetention = 15 * time.Second
	// A problem that comes and goes stays open.
	calmBeforeClosing = 3 * time.Minute

	// ProblemRetention is how long a problem that ended is listed.
	ProblemRetention = 7 * 24 * time.Hour
	// HistoryRetention is how long it counts in the status pages: 30 days, and the one that
	// is not over.
	HistoryRetention = 31 * 24 * time.Hour
	// maxProblems is far above what a fleet has at once.
	maxProblems = 1000
)

// ProblemKey says what a problem is about. A field is empty when the problem has none.
type ProblemKey struct {
	Kind      string `json:"kind"`
	Workspace string `json:"workspace,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	Object    string `json:"object,omitempty"`
}

// FoundProblem is what one pass of the monitoring sees.
type FoundProblem struct {
	ProblemKey
	Severity string
	Message  string
	// ConfirmAfter is how long it must last before it opens.
	ConfirmAfter time.Duration
}

// Problem is a confirmed problem, open or closed.
type Problem struct {
	ID int64 `json:"id"`
	ProblemKey
	Severity    string     `json:"severity"`
	Message     string     `json:"message"`
	FirstSeenAt time.Time  `json:"first_seen_at"`
	LastSeenAt  time.Time  `json:"last_seen_at"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`
	// OfEarlierWorkspace is true when it ended before the workspace that has this name now.
	OfEarlierWorkspace bool `json:"-"`
}

// ProblemEvent is the opening or the end of a problem.
type ProblemEvent struct {
	Problem
	// Sequence orders the events.
	Sequence int64
	At       time.Time
}

// SaveProblems compares what a pass found with what is known: it opens, updates and
// closes problems. Everything it needs is in the database, so that several instances of
// the control plane can do it.
func (s *Store) SaveProblems(ctx context.Context, found []FoundProblem) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The events are numbered in the order of the commits.
		if err := lock(ctx, tx, problemLock); err != nil {
			return err
		}
		batch := &pgx.Batch{}
		for _, p := range found {
			batch.Queue(`INSERT INTO problems (kind, workspace, cluster, object, severity, message, confirm_at)
				VALUES ($1, $2, $3, $4, $5, $6, now() + $7::interval)
				ON CONFLICT (kind, workspace, cluster, object) WHERE closed_at IS NULL
				DO UPDATE SET severity = excluded.severity, message = excluded.message, last_seen_at = now()`,
				p.Kind, p.Workspace, p.Cluster, p.Object, p.Severity, p.Message, p.ConfirmAfter)
		}
		batch.Queue(`UPDATE problems SET opened_at = now(), opened_event = nextval('problem_events')
			WHERE opened_at IS NULL AND last_seen_at = now() AND confirm_at <= now()`)
		batch.Queue("DELETE FROM problems WHERE opened_at IS NULL AND last_seen_at < now() - $1::interval", unconfirmedRetention)
		batch.Queue(`UPDATE problems SET closed_at = now(), closed_event = nextval('problem_events')
			WHERE opened_at IS NOT NULL AND closed_at IS NULL AND last_seen_at < now() - $1::interval`, calmBeforeClosing)
		batch.Queue("DELETE FROM problems WHERE closed_at < now() - $1::interval", HistoryRetention)
		batch.Queue("INSERT INTO watched_hours VALUES (date_trunc('hour', now())) ON CONFLICT DO NOTHING")
		batch.Queue("DELETE FROM watched_hours WHERE hour < now() - $1::interval", HistoryRetention)
		return tx.SendBatch(ctx, batch).Close()
	})
}

const (
	ofEarlierWorkspace = "EXISTS (SELECT FROM workspaces w WHERE w.name = problems.workspace AND w.created_at > problems.last_seen_at)"
	problemColumns     = "id, kind, workspace, cluster, object, severity, message, first_seen_at, last_seen_at, closed_at, " + ofEarlierWorkspace
)

// Problems lists the confirmed problems, the latest first. Those that ended are left out
// unless closed is true.
func (s *Store) Problems(ctx context.Context, closed bool) ([]Problem, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+problemColumns+` FROM problems
		WHERE opened_at IS NOT NULL AND (closed_at IS NULL OR $1 AND closed_at >= now() - $3::interval)
		ORDER BY closed_at IS NOT NULL, opened_event DESC LIMIT $2`, closed, maxProblems, ProblemRetention)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Problem])
}

// ProblemEvents lists the openings, or the ends, that follow a place in the list.
func (s *Store) ProblemEvents(ctx context.Context, closed bool, after int64, since time.Time, limit int) ([]ProblemEvent, error) {
	return queryProblemEvents(ctx, s.pool, closed, eventRange{after, since, limit})
}

// eventRange is a part of the list of events.
type eventRange struct {
	after int64
	since time.Time
	limit int
}

func queryProblemEvents(ctx context.Context, q querier, closed bool, r eventRange) ([]ProblemEvent, error) {
	event := "opened"
	if closed {
		event = "closed"
	}
	query := fmt.Sprintf(`SELECT %s, %[2]s_event, %[2]s_at FROM problems
		WHERE %[2]s_event > $1 AND %[2]s_at >= $2 ORDER BY %[2]s_event LIMIT $3`, problemColumns, event)
	rows, err := q.Query(ctx, query, r.after, r.since, r.limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ProblemEvent])
}

// LastProblemEvent is the current end of the list of events.
func (s *Store) LastProblemEvent(ctx context.Context) (int64, error) {
	return lastProblemEvent(ctx, s.pool)
}

func lastProblemEvent(ctx context.Context, q querier) (int64, error) {
	rows, err := q.Query(ctx, "SELECT coalesce(max(greatest(opened_event, closed_event)), 0) FROM problems")
	if err != nil {
		return 0, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowTo[int64])
}
