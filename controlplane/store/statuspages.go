package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

const kindStatusPage config.Kind = "status_page"

// StatusPage is what anybody who has its link may read.
type StatusPage struct {
	Workspace string `json:"-"`
	// Token is the end of the link.
	Token    string          `json:"-"`
	Title    string          `json:"title"`
	TimeZone string          `json:"time_zone"`
	Services []PublicService `json:"services"`
}

// PublicService is a service, and the name that the public knows.
type PublicService struct {
	Service string `json:"service"`
	Name    string `json:"name"`
}

func queryStatusPages(ctx context.Context, q querier, condition string, args ...any) ([]StatusPage, error) {
	rows, err := q.Query(ctx, "SELECT workspace, token, title, time_zone, services FROM status_pages "+condition, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[StatusPage])
}

// StatusPages lists every page.
func (s *Store) StatusPages(ctx context.Context) ([]StatusPage, error) {
	return queryStatusPages(ctx, s.pool, "")
}

// getStatusPage returns nil when the workspace has none.
func getStatusPage(ctx context.Context, q querier, workspace string) (*StatusPage, error) {
	found, err := queryStatusPages(ctx, q, "WHERE workspace = $1", workspace)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

// StatusPage returns the page of a workspace.
func (s *Store) StatusPage(ctx context.Context, workspace string) (StatusPage, error) {
	found, err := getStatusPage(ctx, s.pool, workspace)
	if err != nil {
		return StatusPage{}, err
	}
	if found == nil {
		return StatusPage{}, ErrNotFound
	}
	return *found, nil
}

// PutStatusPage creates or replaces the page of a workspace. A page that exists keeps its
// token, which is returned.
func (s *Store) PutStatusPage(ctx context.Context, wanted StatusPage) (StatusPage, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := getStatusPage(ctx, tx, wanted.Workspace)
		if err != nil {
			return err
		}
		entry := AuditEntry{
			Action: config.ActionCreate, Workspace: &wanted.Workspace, Kind: kindStatusPage, Name: "status-page", After: describeStatusPage(wanted),
		}
		if before != nil {
			entry.Action, entry.Before, wanted.Token = config.ActionUpdate, describeStatusPage(*before), before.Token
		}
		if _, err := tx.Exec(ctx, `INSERT INTO status_pages (workspace, token, title, time_zone, services) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (workspace) DO UPDATE SET title = $3, time_zone = $4, services = $5`,
			wanted.Workspace, wanted.Token, wanted.Title, wanted.TimeZone, wanted.Services); err != nil {
			return err
		}
		return record(ctx, tx, entry)
	})
	if sqlState(err) == foreignKeyViolation {
		return StatusPage{}, ErrNotFound
	}
	return wanted, err
}

// DeleteStatusPage closes the page of a workspace. Its link never works again.
func (s *Store) DeleteStatusPage(ctx context.Context, workspace string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := getStatusPage(ctx, tx, workspace)
		if err != nil {
			return err
		}
		if before == nil {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, "DELETE FROM status_pages WHERE workspace = $1", workspace); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{
			Action: config.ActionDelete, Workspace: &workspace, Kind: kindStatusPage, Name: "status-page", Before: describeStatusPage(*before),
		})
	})
}

// describeStatusPage leaves the token out: every reader of the workspace sees the audit log.
func describeStatusPage(p StatusPage) json.RawMessage {
	document, _ := json.Marshal(p) // strings only
	return document
}

// ProblemsSince lists the confirmed problems of a kind that were still there after since,
// open or closed, the oldest first. Those of an earlier workspace with this name are left out.
func (s *Store) ProblemsSince(ctx context.Context, kind, workspace string, since time.Time) ([]Problem, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+problemColumns+` FROM problems
		WHERE opened_at IS NOT NULL AND kind = $1 AND workspace = $2 AND last_seen_at >= $3
			AND NOT `+ofEarlierWorkspace+` ORDER BY first_seen_at`, kind, workspace, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Problem])
}

// WatchedHours lists the hours when something looked for problems, by their beginning.
func (s *Store) WatchedHours(ctx context.Context) ([]time.Time, error) {
	rows, err := s.pool.Query(ctx, "SELECT hour FROM watched_hours ORDER BY hour")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[time.Time])
}
