package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	kindAlerts config.Kind = "alerts"

	// Older news is not sent: the emails were off, or the control plane was down.
	alertWindow = time.Hour
	// An email that no server accepted for a day is no news any more.
	emailRetention = 24 * time.Hour
	// maxNews is far above what happens between two passes.
	maxNews = 1000
)

// Alerts says who receives the problems by email.
type Alerts struct {
	// Workspace is empty for those who receive everything.
	Workspace   string   `json:"-"`
	Addresses   []string `json:"addresses"`
	MinSeverity string   `json:"min_severity"`
}

// Email is a message to one person.
type Email struct {
	ID        int64
	Recipient string
	Subject   string
	Body      string
	CreatedAt time.Time
}

// News is what happened since the last emails, and who may want to know.
type News struct {
	Opened, Ended []Problem
	Alerts        []Alerts
	Clusters      []Cluster
}

func queryAlerts(ctx context.Context, q querier, condition string, args ...any) ([]Alerts, error) {
	rows, err := q.Query(ctx, "SELECT coalesce(workspace, ''), addresses, min_severity FROM alerts "+condition, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Alerts])
}

// getAlerts returns nil when nobody receives anything.
func getAlerts(ctx context.Context, q querier, workspace string) (*Alerts, error) {
	found, err := queryAlerts(ctx, q, "WHERE coalesce(workspace, '') = $1", workspace)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

// Alerts returns who receives the problems of a workspace, or everything when it is empty.
func (s *Store) Alerts(ctx context.Context, workspace string) (Alerts, error) {
	found, err := getAlerts(ctx, s.pool, workspace)
	if err != nil {
		return Alerts{}, err
	}
	if found == nil {
		return Alerts{}, ErrNotFound
	}
	return *found, nil
}

// PutAlerts replaces who receives the problems. The new addresses receive welcome, unless
// it is nil.
func (s *Store) PutAlerts(ctx context.Context, wanted Alerts, welcome *Email) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := getAlerts(ctx, tx, wanted.Workspace)
		if err != nil {
			return err
		}
		entry := AuditEntry{Action: config.ActionCreate, Kind: kindAlerts, Name: "alerts"}
		if wanted.Workspace != "" {
			entry.Workspace = &wanted.Workspace
		}
		var known []string
		if before != nil {
			entry.Action, entry.Before, known = config.ActionUpdate, describeAlerts(*before, false), before.Addresses
		}
		entry.After = describeAlerts(wanted, !slices.Equal(known, wanted.Addresses))
		batch := &pgx.Batch{}
		batch.Queue(`INSERT INTO alerts (workspace, addresses, min_severity) VALUES (nullif($1, ''), $2, $3)
			ON CONFLICT (coalesce(workspace, '')) DO UPDATE SET addresses = $2, min_severity = $3`,
			wanted.Workspace, wanted.Addresses, wanted.MinSeverity)
		for _, address := range wanted.Addresses {
			if welcome != nil && !slices.Contains(known, address) {
				queueEmail(batch, Email{Recipient: address, Subject: welcome.Subject, Body: welcome.Body})
			}
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		return record(ctx, tx, entry)
	})
	if sqlState(err) == foreignKeyViolation {
		return ErrNotFound
	}
	return err
}

// describeAlerts tells how many people receive the problems, not who: see changes.
func describeAlerts(a Alerts, changed bool) json.RawMessage {
	document, _ := json.Marshal(struct { // numbers, strings and booleans always encode
		Recipients  int    `json:"recipients"`
		Changed     bool   `json:"addresses_changed,omitempty"`
		MinSeverity string `json:"min_severity"`
	}{len(a.Addresses), changed, a.MinSeverity})
	return document
}

func queueEmail(batch *pgx.Batch, e Email) {
	batch.Queue("INSERT INTO emails (recipient, subject, body) VALUES ($1, $2, $3)", e.Recipient, e.Subject, e.Body)
}

// WriteEmails gives what happened since the last call to write, and keeps the emails that
// it returns until they are sent. With several instances, only one sees each event.
func (s *Store) WriteEmails(ctx context.Context, write func(News) []Email) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// No event may appear between the news and the cursor.
		if err := lock(ctx, tx, problemLock); err != nil {
			return err
		}
		last, err := lastProblemEvent(ctx, tx)
		if err != nil {
			return err
		}
		var seen int64
		err = tx.QueryRow(ctx, "SELECT event FROM alerts_cursor").Scan(&seen)
		if errors.Is(err, pgx.ErrNoRows) { // what is already open is no news
			_, err = tx.Exec(ctx, "INSERT INTO alerts_cursor VALUES ($1)", last)
			return err
		}
		if err != nil || last <= seen {
			return err
		}
		news, err := newsSince(ctx, tx, seen)
		if err != nil {
			return err
		}
		batch := &pgx.Batch{}
		for _, email := range write(news) {
			queueEmail(batch, email)
		}
		batch.Queue("UPDATE alerts_cursor SET event = $1", last)
		return tx.SendBatch(ctx, batch).Close()
	})
}

func newsSince(ctx context.Context, tx pgx.Tx, seen int64) (News, error) {
	var news News
	since := time.Now().Add(-alertWindow)
	for closed, list := range map[bool]*[]Problem{false: &news.Opened, true: &news.Ended} {
		events, err := queryProblemEvents(ctx, tx, closed, eventRange{seen, since, maxNews})
		if err != nil {
			return news, err
		}
		for _, event := range events {
			*list = append(*list, event.Problem)
		}
	}
	var err error
	if news.Alerts, err = queryAlerts(ctx, tx, "ORDER BY workspace NULLS FIRST"); err != nil {
		return news, err
	}
	news.Clusters, err = listClusters(ctx, tx)
	return news, err
}

// TakeEmail returns an email to send, or ErrNotFound. Unless it is then deleted, it comes
// back later: after a minute, then two, then four, an hour at most.
func (s *Store) TakeEmail(ctx context.Context) (Email, error) {
	if _, err := s.pool.Exec(ctx, "DELETE FROM emails WHERE created_at < now() - $1::interval", emailRetention); err != nil {
		return Email{}, err
	}
	rows, err := s.pool.Query(ctx, `UPDATE emails
		SET attempts = attempts + 1, next_try_at = now() + interval '1 minute' * least(60, power(2, least(attempts, 6)))
		WHERE id = (SELECT id FROM emails WHERE next_try_at <= now() ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING id, recipient, subject, body, created_at`)
	if err != nil {
		return Email{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Email]))
}

// DeleteEmail forgets an email that was sent.
func (s *Store) DeleteEmail(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, "DELETE FROM emails WHERE id = $1", id)
	return err
}
