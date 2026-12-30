package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/settings"
)

// DataPlane is the last known state of a gateway.
type DataPlane struct {
	Name string `json:"name"`
	// Cluster is empty for a gateway that receives the whole configuration.
	Cluster         string          `json:"cluster,omitempty"`
	AgentVersion    string          `json:"agent_version"`
	SnapshotVersion uint64          `json:"snapshot_version"`
	LastError       string          `json:"last_error,omitempty"`
	Status          json.RawMessage `json:"status"`
	FirstSeenAt     time.Time       `json:"first_seen_at"`
	LastSeenAt      time.Time       `json:"last_seen_at"`
	// CertificateStartsAt and CertificateExpiresAt are about the one that the gateway shows
	// here. Nil for a pod.
	CertificateStartsAt  *time.Time `json:"-"`
	CertificateExpiresAt *time.Time `json:"certificate_expires_at,omitempty"`
	// CertificateLine names this certificate and the ones that renew it, see pki.Line.
	CertificateLine string `json:"-"`
	// ReplacedCertificateExpiresAt is about the one of its files. Nil unless it renewed it.
	ReplacedCertificateExpiresAt *time.Time `json:"-"`
	// Ephemeral data planes are forgotten when they stop reporting.
	Ephemeral bool `json:"-"`
	// ReportPeriod is the time between two reports.
	ReportPeriod time.Duration `json:"-"`
	// Settings are only for the administrators: GatewaySettings returns them.
	Settings []settings.Setting `json:"-" db:"-"`
}

const (
	// missedReports are normal: one is lost, or late.
	missedReports = 3
	// minSilence leaves the gateways the time to come back when the control plane restarts.
	minSilence = 30 * time.Second
)

// LongestSilence is how long a gateway that works may say nothing.
func LongestSilence(reportPeriod time.Duration) time.Duration {
	return max(minSilence, missedReports*reportPeriod)
}

// SaveDataPlane records a report of a gateway, unless an administrator removed it: its
// connection stays open for a few seconds.
func (s *Store) SaveDataPlane(ctx context.Context, d DataPlane) error {
	if len(d.Status) == 0 {
		d.Status = json.RawMessage("{}")
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO data_planes (name, cluster, agent_version, snapshot_version, last_error, status, certificate_starts_at, certificate_expires_at, certificate_line, replaced_certificate_expires_at, ephemeral, settings, report_period)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13 WHERE NOT EXISTS (SELECT FROM removed_certificates WHERE line = $9)
		ON CONFLICT (name) DO UPDATE SET cluster = excluded.cluster, agent_version = excluded.agent_version,
			snapshot_version = excluded.snapshot_version, last_error = excluded.last_error,
			status = excluded.status, certificate_starts_at = excluded.certificate_starts_at,
			certificate_expires_at = excluded.certificate_expires_at, certificate_line = excluded.certificate_line,
			replaced_certificate_expires_at = excluded.replaced_certificate_expires_at,
			ephemeral = excluded.ephemeral, settings = excluded.settings, report_period = excluded.report_period, last_seen_at = now()`,
		d.Name, d.Cluster, d.AgentVersion, d.SnapshotVersion, d.LastError, d.Status, d.CertificateStartsAt, d.CertificateExpiresAt, d.CertificateLine, d.ReplacedCertificateExpiresAt, d.Ephemeral, d.Settings, d.ReportPeriod)
	return err
}

// lastGatewayRetention is how long the last gateways of a cluster stay known.
const lastGatewayRetention = 24 * time.Hour

// ForgetEphemeral removes the ephemeral gateways that reported nothing for a
// while. When their whole cluster is silent, they stay longer: a cluster that is down
// must not look like one that never had a gateway.
func (s *Store) ForgetEphemeral(ctx context.Context, silence time.Duration) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM data_planes AS gone WHERE ephemeral AND last_seen_at < now() - $1::interval
		AND (last_seen_at < now() - $2::interval OR EXISTS (
			SELECT FROM data_planes AS other WHERE other.cluster = gone.cluster AND other.last_seen_at >= now() - $1::interval))`,
		silence, lastGatewayRetention)
	return err
}

// DataPlanes lists the gateways that reported, by name.
func (s *Store) DataPlanes(ctx context.Context) ([]DataPlane, error) {
	// The activity names objects of every workspace: see the functions below.
	rows, err := s.pool.Query(ctx, `SELECT name, cluster, agent_version, snapshot_version, last_error, status - 'activity', first_seen_at, last_seen_at, certificate_starts_at, certificate_expires_at, certificate_line, replaced_certificate_expires_at, ephemeral, report_period
		FROM data_planes ORDER BY name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[DataPlane])
}

// GatewaySettings is what a gateway reads from its environment.
type GatewaySettings struct {
	Name, Cluster string
	// Settings is nil when the gateway does not tell them.
	Settings []settings.Setting
}

// GatewaySettings returns the active settings of each gateway, by name.
func (s *Store) GatewaySettings(ctx context.Context) ([]GatewaySettings, error) {
	rows, err := s.pool.Query(ctx, "SELECT name, cluster, settings FROM data_planes ORDER BY name")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[GatewaySettings])
}

// Report is what a gateway last said on a subject.
type Report struct {
	Cluster    string
	LastSeenAt time.Time
	// ReportPeriod is the time between two reports of this gateway.
	ReportPeriod time.Duration
	Content      json.RawMessage
}

// Activities returns what each gateway said of the services and the consumers.
func (s *Store) Activities(ctx context.Context) ([]Report, error) {
	return s.reports(ctx, "SELECT cluster, last_seen_at, report_period, (status->'activity') - 'findings' - 'budgets' - 'bans' - 'countries' - 'certificates' FROM data_planes WHERE status ? 'activity' ORDER BY name")
}

// Findings returns what the plugins of each gateway found suspicious.
func (s *Store) Findings(ctx context.Context) ([]Report, error) {
	return s.reports(ctx, "SELECT cluster, last_seen_at, report_period, status->'activity'->'findings' FROM data_planes WHERE status->'activity' ? 'findings' ORDER BY name")
}

// TokenBudgets returns what the consumers used of their token budgets on each gateway.
func (s *Store) TokenBudgets(ctx context.Context) ([]Report, error) {
	return s.reports(ctx, "SELECT cluster, last_seen_at, report_period, status->'activity'->'budgets' FROM data_planes WHERE status->'activity' ? 'budgets' ORDER BY name")
}

// Countries returns how many requests each gateway received from each country.
func (s *Store) Countries(ctx context.Context) ([]Report, error) {
	return s.reports(ctx, "SELECT cluster, last_seen_at, report_period, status->'activity'->'countries' FROM data_planes WHERE status->'activity' ? 'countries' ORDER BY name")
}

// FileCertificates returns when the certificates that each gateway reads from files expire.
func (s *Store) FileCertificates(ctx context.Context) ([]Report, error) {
	return s.reports(ctx, "SELECT cluster, last_seen_at, report_period, status->'activity'->'certificates' FROM data_planes WHERE status->'activity' ? 'certificates' ORDER BY name")
}

func (s *Store) reports(ctx context.Context, query string) ([]Report, error) {
	rows, err := s.pool.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Report])
}
