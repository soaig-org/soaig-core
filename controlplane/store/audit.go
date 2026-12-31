package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

// Kinds of objects that are in the audit log and not in the configuration.
const (
	kindWorkspace config.Kind = "workspace"
	kindUser      config.Kind = "user"
	kindToken     config.Kind = "token"
	// Not "plugin", which is the configuration of one.
	kindInstalledPlugin config.Kind = "installed_plugin"
)

// MinAuditRetention leaves the entries that may still wait for a SIEM.
const MinAuditRetention = forwardRetention

type authorKey struct{}

// WithAuthor names who is behind the writes made with the context.
func WithAuthor(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, authorKey{}, name)
}

func authorOf(ctx context.Context) string {
	if name, known := ctx.Value(authorKey{}).(string); known {
		return name
	}
	return "control-plane"
}

// AuditEntry is one object that changed.
type AuditEntry struct {
	ID     int64         `json:"id"`
	At     time.Time     `json:"at"`
	Author string        `json:"author"`
	Action config.Action `json:"action"`
	// Workspace is nil for what belongs to none, such as a user.
	Workspace *string         `json:"workspace,omitempty"`
	Kind      config.Kind     `json:"kind"`
	Name      string          `json:"name"`
	Before    json.RawMessage `json:"before,omitempty"`
	After     json.RawMessage `json:"after,omitempty"`
}

// AuditFilter chooses entries. An empty field accepts everything.
type AuditFilter struct {
	Workspace, Kind, Name, Author string
	// WorkspacesOnly leaves out what belongs to no workspace: users and clusters.
	WorkspacesOnly bool
	// CurrentOnly leaves out what an earlier workspace with the name in Workspace did.
	CurrentOnly bool
	// Before is the identifier where the previous page ended.
	Before int64
	Limit  int
}

// Audit lists the entries that match, the latest first.
func (s *Store) Audit(ctx context.Context, f AuditFilter) ([]AuditEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, at, author, action, workspace, kind, name, before, after FROM audit_log
		WHERE ($1 = '' OR workspace = $1) AND ($2 = '' OR kind = $2) AND ($3 = '' OR name = $3)
			AND ($4 = '' OR author = $4) AND ($5 = 0 OR id < $5) AND (workspace IS NOT NULL OR NOT $7)
			AND (NOT $8 OR id >= coalesce(
				(SELECT max(id) FROM audit_log WHERE workspace = $1 AND kind = 'workspace' AND action = 'create'), 0))
		ORDER BY id DESC LIMIT $6`, f.Workspace, f.Kind, f.Name, f.Author, f.Before, f.Limit, f.WorkspacesOnly, f.CurrentOnly)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[AuditEntry])
}

// ForgetAudit deletes the entries that are older, and tells how many. It keeps MinAuditRetention
// whatever its caller asks.
func (s *Store) ForgetAudit(ctx context.Context, age time.Duration) (int64, error) {
	deleted, err := s.pool.Exec(ctx, "DELETE FROM audit_log WHERE at < now() - $1::interval", max(age, MinAuditRetention))
	return deleted.RowsAffected(), err
}

// record adds an entry, in the transaction of the change itself.
func record(ctx context.Context, tx pgx.Tx, e AuditEntry) error {
	if e.Author == "" {
		e.Author = authorOf(ctx)
	}
	_, err := tx.Exec(ctx, `INSERT INTO audit_log (author, action, workspace, kind, name, before, after)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		e.Author, e.Action, e.Workspace, e.Kind, e.Name, e.Before, e.After)
	return err
}

// recordChanges adds an entry for each change of the configuration. entities is
// the state before them.
func recordChanges(ctx context.Context, tx pgx.Tx, entities []config.Entity, changes []config.Change) error {
	before := make(map[string]json.RawMessage, len(entities))
	for _, e := range entities {
		before[e.ID] = e.Spec
	}
	for _, change := range changes {
		entry := AuditEntry{
			Action: change.Action, Workspace: &change.Entity.Workspace, Kind: change.Kind, Name: change.Name,
			Before: before[change.Entity.ID],
		}
		if change.Action != config.ActionDelete {
			entry.After = change.Entity.Spec
		}
		if err := record(ctx, tx, entry); err != nil {
			return err
		}
	}
	return nil
}
