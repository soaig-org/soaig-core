package monitoring

import (
	"slices"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// Families of problems.
const (
	familyStability = "stability"
	familyAttack    = "attack"
	familySecurity  = "security"
	familyQuota     = "quota"
)

// Severities, the worst first.
const (
	critical = "critical"
	warning  = "warning"
	info     = "info"
)

// Kinds of problems.
const (
	ClusterDown           = "cluster_down"
	GatewayOffline        = "gateway_offline"
	ConfigurationRefused  = "configuration_refused"
	GatewaySaturated      = "gateway_saturated"
	ServiceFailing        = "service_failing"
	AttackWave            = "attack_wave"
	AttacksNotRefused     = "attacks_not_refused"
	ManyBans              = "many_bans"
	WrongPasswords        = "wrong_passwords"
	GatewayRefused        = "gateway_refused"
	AdministratorAdded    = "administrator_added"
	UpgradeNeeded         = "upgrade_needed"
	BudgetNearlyUsed      = "budget_nearly_used"
	CostBudgetNearlySpent = "cost_budget_nearly_spent"
	CostBudgetSpent       = "cost_budget_spent"
	CertificateExpiring   = "certificate_expiring"
	CertificateExpired    = "certificate_expired"
	CertificateNotIssued  = "certificate_not_issued"
	// ReplacedCertificateExpired is about the first certificate of a gateway that renews it.
	ReplacedCertificateExpired = "replaced_certificate_expired"
	// ControlPlaneCertificate is for the administrators only, unlike the others.
	ControlPlaneCertificate = "control_plane_certificate"
)

// confirmAfter is a bit less than a period: a problem opens when the next pass still
// sees it.
const confirmAfter = 8 * time.Second

// kind is what does not change from one problem to another.
type kind struct {
	family, severity string
	confirmAfter     time.Duration
	// platform is true for what concerns the control plane itself, and no workspace.
	platform bool
}

var kinds = map[string]kind{
	ClusterDown:             {family: familyStability, severity: critical, confirmAfter: confirmAfter},
	GatewayOffline:          {family: familyStability, severity: warning, confirmAfter: confirmAfter},
	ConfigurationRefused:    {family: familyStability, severity: warning, confirmAfter: confirmAfter},
	GatewaySaturated:        {family: familyStability, severity: warning, confirmAfter: confirmAfter},
	ServiceFailing:          {family: familyStability, severity: critical, confirmAfter: confirmAfter},
	AttackWave:              {family: familyAttack, severity: warning, confirmAfter: confirmAfter},
	AttacksNotRefused:       {family: familyAttack, severity: warning, confirmAfter: confirmAfter},
	ManyBans:                {family: familyAttack, severity: warning, confirmAfter: confirmAfter},
	CertificateExpiring:     {family: familyStability, severity: warning, confirmAfter: confirmAfter},
	CertificateExpired:      {family: familyStability, severity: critical, confirmAfter: confirmAfter},
	CertificateNotIssued:    {family: familyStability, severity: warning, confirmAfter: confirmAfter},
	ControlPlaneCertificate: {family: familyStability, severity: warning, confirmAfter: confirmAfter, platform: true},
	WrongPasswords:          {family: familySecurity, severity: warning, confirmAfter: confirmAfter, platform: true},
	GatewayRefused:          {family: familySecurity, severity: warning, confirmAfter: confirmAfter, platform: true},
	AdministratorAdded:      {family: familySecurity, severity: info, confirmAfter: 0, platform: true},
	// Nothing is broken: the gateway only depends on its folder from now on.
	ReplacedCertificateExpired: {family: familyStability, severity: info, confirmAfter: confirmAfter},
	// During an update, every gateway is late for a while.
	UpgradeNeeded:         {family: familySecurity, severity: info, confirmAfter: time.Hour},
	BudgetNearlyUsed:      {family: familyQuota, severity: info, confirmAfter: confirmAfter},
	CostBudgetNearlySpent: {family: familyQuota, severity: warning, confirmAfter: confirmAfter},
	CostBudgetSpent:       {family: familyQuota, severity: critical, confirmAfter: confirmAfter},
}

// Family groups the kinds of problems. It is empty for an unknown kind.
func Family(name string) string { return kinds[name].family }

// OfPlatform tells whether only an administrator may know a problem of this kind. A
// kind that this version does not know stays private.
func OfPlatform(name string) bool {
	known, found := kinds[name]
	return !found || known.platform
}

func found(key store.ProblemKey, message string) store.FoundProblem {
	k := kinds[key.Kind]
	return store.FoundProblem{ProblemKey: key, Severity: k.severity, Message: message, ConfirmAfter: k.confirmAfter}
}

// severities start with the worst one.
var severities = []string{critical, warning, info}

// IsSeverity tells whether a severity exists.
func IsSeverity(name string) bool { return slices.Contains(severities, name) }

// AtLeast tells whether a severity is as bad as another one, or worse.
func AtLeast(severity, least string) bool {
	return slices.Index(severities, severity) <= slices.Index(severities, least)
}

// SortBySeverity puts the worst first, and keeps the order of the others.
func SortBySeverity[T any](items []T, severity func(T) string) {
	slices.SortStableFunc(items, func(x, y T) int {
		return slices.Index(severities, severity(x)) - slices.Index(severities, severity(y))
	})
}
