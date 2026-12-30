package adminapi

import (
	"context"
	"encoding/json"
	"regexp"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/monitoring"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	// A new administrator is news for this long.
	recentChange = time.Hour
	// More changes than this in an hour hide the oldest ones.
	maxRecentChanges = 100
)

// NewObserver returns what the monitoring sees: the same as an administrator.
func NewObserver(options Options) func(context.Context) (monitoring.Observation, error) {
	if options.Now == nil {
		options.Now = time.Now
	}
	s := &server{Options: options}
	everything := caller{Caller: store.Caller{Name: "monitoring", Rights: store.Rights{Administrator: true}}}
	return func(ctx context.Context) (monitoring.Observation, error) {
		o := monitoring.Observation{Now: s.Now(), Bans: map[string]int{}}
		o.ControlPlaneCertificate = s.ownLifetime()
		o.WrongPasswords, o.RefusedGateways = s.Signals.Recent()
		ctx = context.WithValue(ctx, callerKey{}, everything)
		for _, observe := range []func(context.Context, *monitoring.Observation) error{
			s.observeGateways, s.observeServices, s.observeAttacks, s.observeBudgets, s.observeCostBudgets, s.observeCertificates, s.observeFileCertificates, s.observeAdministrators,
		} {
			if err := observe(ctx, &o); err != nil {
				return o, err
			}
		}
		return o, nil
	}
}

func (s *server) observeGateways(ctx context.Context, o *monitoring.Observation) error {
	nodes, _, err := s.fleet(ctx, "")
	for _, node := range nodes {
		o.Gateways = append(o.Gateways, monitoring.Gateway{
			Name: node.Name, Cluster: node.Cluster, Ephemeral: node.Ephemeral, Silence: o.Now.Sub(node.LastSeenAt),
			Online: !s.silent(node.LastSeenAt, node.ReportPeriod), Saturated: loadOf(node).Saturated,
			ConfigurationRefused: node.LastError != "", UpgradeNeeded: node.UpgradeNeeded,
			Certificate: lifetimeOf(node.DataPlane), ReplacedCertificateEnd: node.ReplacedCertificateExpiresAt,
		})
	}
	return err
}

// gatewayLoad is the part of the status that says how full a gateway is.
type gatewayLoad struct {
	Saturated         bool `json:"saturated"`
	ConnectionsActive int  `json:"connections_active"`
	ConnectionsLimit  int  `json:"connections_limit"`
	Workers           []struct {
		CPU float64 `json:"cpu"`
		Lag float64 `json:"event_loop_lag"`
	} `json:"worker_load"`
}

// loadOf reads nothing from a gateway that is too old to say it.
func loadOf(node dataPlane) gatewayLoad {
	var load gatewayLoad
	_ = json.Unmarshal(node.Status, &load)
	return load
}

// The names below come from the reports. A gateway that was stolen could write anything
// there: what cannot be a name is left out.

func (s *server) observeServices(ctx context.Context, o *monitoring.Observation) error {
	joined, err := s.currentActivity(ctx)
	services, _ := joined.sorted()
	for _, service := range services {
		if config.ValidName(service.Name) {
			o.Services = append(o.Services, monitoring.Service{
				Workspace: service.Workspace, Name: service.Name, Requests: service.Requests, Errors: service.Errors,
				Targets: service.Targets, UnhealthyTargets: service.UnhealthyTargets,
			})
		}
	}
	return err
}

func (s *server) observeAttacks(ctx context.Context, o *monitoring.Observation) error {
	joined, err := s.currentFindings(ctx)
	if err != nil {
		return err
	}
	for _, count := range joined.sortedCounts() {
		if config.ValidName(count.Route) {
			o.Attacks = append(o.Attacks, monitoring.Attacks{
				Workspace: count.Workspace, Route: count.Route, Hour: count.At.Time, Refused: count.Refused, Requests: count.Requests,
			})
		}
	}
	bans, err := s.currentBans(ctx)
	for client := range bans {
		o.Bans[client.Workspace]++
	}
	return err
}

func (s *server) observeBudgets(ctx context.Context, o *monitoring.Observation) error {
	budgets, err := s.currentBudgets(ctx, "", "")
	for _, budget := range budgets {
		if config.ValidName(budget.Consumer) {
			o.Budgets = append(o.Budgets, monitoring.Budget{
				Workspace: budget.Workspace, Consumer: budget.Consumer, Used: budget.Used, Limit: float64(budget.Limit),
			})
		}
	}
	return err
}

func (s *server) observeCostBudgets(ctx context.Context, o *monitoring.Observation) error {
	budgets, err := s.Store.CostBudgets(ctx, o.Now.UTC().Format(monthLayout), "")
	for _, b := range budgets {
		spent, _ := b.Spent.Float64() // PostgreSQL only writes numbers
		limit, _ := b.Budget.Float64()
		o.CostBudgets = append(o.CostBudgets, monitoring.CostBudget{
			Workspace: b.Workspace, Name: b.Name, Currency: b.Currency, Spent: spent, Budget: limit, AlertAt: b.AlertAt,
			Blocks: b.OverBudget == config.BlockOverBudget, EachConsumer: b.EachConsumer, Consumer: b.Consumer,
		})
	}
	return err
}

func (s *server) observeCertificates(ctx context.Context, o *monitoring.Observation) error {
	hosts, err := s.Store.HostCertificates(ctx)
	for _, h := range hosts {
		o.Certificates = append(o.Certificates, monitoring.Certificate(h))
	}
	return err
}

// lifetimeOf is nil for a pod.
func lifetimeOf(node store.DataPlane) *monitoring.Lifetime {
	if node.CertificateStartsAt == nil || node.CertificateExpiresAt == nil {
		return nil
	}
	return &monitoring.Lifetime{Start: *node.CertificateStartsAt, End: *node.CertificateExpiresAt}
}

// ownLifetime is nil when the certificate cannot be read: the other problems must still
// be found.
func (s *server) ownLifetime() *monitoring.Lifetime {
	if s.Certificate == nil {
		return nil
	}
	certificate, err := s.Certificate()
	if err != nil {
		s.Logger.Error("cannot read the certificate of the control plane", "error", err)
		return nil
	}
	return &monitoring.Lifetime{Start: certificate.NotBefore, End: certificate.NotAfter}
}

// certificateHost may have a wildcard. A sentence does not pass.
var certificateHost = regexp.MustCompile(`^[a-z0-9*._-]{1,253}$`)

func (s *server) observeFileCertificates(ctx context.Context, o *monitoring.Observation) error {
	return s.joinReports(ctx, s.Store.FileCertificates, func(latest store.Report, _ func(string) bool) error {
		// Written by dataplane/soaig/certificates.lua.
		var report []struct {
			Host      string   `json:"host"`
			ExpiresAt unixTime `json:"expires_at"`
		}
		if err := json.Unmarshal(latest.Content, &report); err != nil {
			return err
		}
		for _, c := range report {
			if certificateHost.MatchString(c.Host) {
				o.FileCertificates = append(o.FileCertificates, monitoring.FileCertificate{
					Cluster: latest.Cluster, Host: c.Host, NotAfter: c.ExpiresAt.Time,
				})
			}
		}
		return nil
	})
}

// observeAdministrators reads who received every right lately, a user or a group.
func (s *server) observeAdministrators(ctx context.Context, o *monitoring.Observation) error {
	for _, kind := range []string{"user", "group"} {
		entries, err := s.Store.Audit(ctx, store.AuditFilter{Kind: kind, Limit: maxRecentChanges})
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if o.Now.Sub(entry.At) < recentChange && isAdministrator(entry.After) && !isAdministrator(entry.Before) {
				o.Administrators = append(o.Administrators, kind+" "+safeName(entry.Name))
			}
		}
	}
	return nil
}

func isAdministrator(document json.RawMessage) bool {
	var rights store.Rights
	_ = json.Unmarshal(document, &rights) // there is none before a creation
	return rights.Administrator
}

// personName has no space: an identity provider lets people write what they want in
// their name, but a sentence does not pass.
var personName = regexp.MustCompile(`^[\pL\pN._@+:/-]{1,128}$`)

func safeName(name string) string {
	if personName.MatchString(name) {
		return name
	}
	return "(name with unusual characters)"
}
