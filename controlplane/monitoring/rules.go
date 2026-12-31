package monitoring

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

const (
	// A gateway that is silent for longer was removed, and is no news.
	forgottenAfter = 24 * time.Hour

	// Fewer errors say little about a service that few people call.
	minServiceErrors = 5

	// The gateways count the attacks by hour. At the beginning of an hour, its count
	// says nothing yet: the hour before counts too.
	hourStart = 10 * time.Minute
	// A wave is this many suspicious requests, and this many times the usual number: the
	// median of the hours before, so that a wave that lasts does not become usual.
	minWave     = 100
	waveFactor  = 5
	hoursBefore = 22
	// Fewer suspicious requests that went through may be false positives.
	minNotRefused = 20

	manyBans           = 10
	manyWrongPasswords = 10
	nearlyUsed         = 0.9

	// Time to ask for another certificate, and to deploy it.
	expiresSoon = 14 * 24 * time.Hour
	// Or the last third of a certificate that lives for less than six weeks.
	lastPart = 3
)

// Observation is what the control plane knows at one moment. Its names all come from the
// configuration or from a verified identity, never from a client.
type Observation struct {
	Now              time.Time
	Gateways         []Gateway
	Services         []Service
	Attacks          []Attacks
	Bans             map[string]int // by workspace
	Budgets          []Budget
	CostBudgets      []CostBudget
	Certificates     []Certificate
	FileCertificates []FileCertificate
	// ControlPlaneCertificate is the one that every gateway checks. Nil when it is not known.
	ControlPlaneCertificate *Lifetime
	Administrators          []string // added lately
	WrongPasswords          int
	// RefusedGateways are the names of those that could not connect.
	RefusedGateways []string
}

// Gateway is the state of a gateway.
type Gateway struct {
	Name, Cluster string
	// Silence is the time since its last report.
	Silence time.Duration
	// Ephemeral gateways are replaced by others with another name.
	Ephemeral                                              bool
	Online, Saturated, ConfigurationRefused, UpgradeNeeded bool
	// Certificate is the one that links it to the control plane. Nil for a pod.
	Certificate *Lifetime
	// ReplacedCertificateEnd is about the one of its files, when it uses one that it renewed.
	ReplacedCertificateEnd *time.Time
}

// Lifetime is the one of a certificate. Start is zero when it is not known.
type Lifetime struct{ Start, End time.Time }

// Service is how a service answered over the last two minutes.
type Service struct {
	Workspace, Name           string
	Requests, Errors          uint64
	Targets, UnhealthyTargets int
}

// Attacks counts the suspicious requests of a route during one hour.
type Attacks struct {
	Workspace, Route string
	Hour             time.Time
	Refused          bool
	Requests         uint64
}

// Budget is what a consumer used of its tokens.
type Budget struct {
	Workspace, Consumer string
	Used, Limit         float64
}

// CostBudget is what the calls of a workspace cost this month.
type CostBudget struct {
	Workspace, Name, Currency string
	Spent, Budget             float64
	// AlertAt is the part of the budget that gives a first warning.
	AlertAt float64
	// Blocks is true when the gateways refuse the calls once it is spent.
	Blocks bool
	// EachConsumer is true when Consumer has this budget for itself. It is empty for the
	// calls without consumer.
	EachConsumer bool
	Consumer     string
}

// Certificate is the one that the gateways use for a host.
type Certificate struct {
	Workspace, Host string
	// NotAfter is zero while a first automatic certificate is awaited.
	NotAfter time.Time
	// Automatic certificates may live for a few days only. The control plane renews them in
	// time, unless it is Failing.
	Automatic bool
	Failing   bool
	// Client is the name of a certificate that the gateways show to services. It has no host.
	Client string
	// Issued is true when Client is a client of the workspace instead, whose certificate comes
	// from its authority.
	Issued bool
	// Service is the one whose server has this certificate, from the authority of its
	// workspace. It has no Host.
	Service string
	// NotBefore is only known for the certificates that an authority of a workspace signed.
	NotBefore time.Time
}

// FileCertificate is one that the gateways of a cluster read from their disk.
type FileCertificate struct {
	Cluster, Host string
	NotAfter      time.Time
}

// Detect applies every rule.
func Detect(o Observation) []store.FoundProblem {
	var problems []store.FoundProblem
	for _, rule := range []func(Observation) []store.FoundProblem{
		clusters, gateways, services, attacks, bans, budgets, costBudgets, certificates, fileCertificates, gatewayCertificates, replacedCertificates, controlPlaneCertificate, platform,
	} {
		problems = append(problems, rule(o)...)
	}
	return problems
}

func clusters(o Observation) []store.FoundProblem {
	known, online := map[string]int{}, map[string]int{}
	for _, gateway := range o.Gateways {
		if gateway.Silence < forgottenAfter {
			known[gateway.Cluster]++
		}
		if gateway.Online {
			online[gateway.Cluster]++
		}
	}
	var problems []store.FoundProblem
	for _, cluster := range slices.Sorted(maps.Keys(known)) {
		if online[cluster] > 0 {
			continue
		}
		message := fmt.Sprintf("No gateway of the cluster %s is online.", cluster)
		if cluster == "" {
			message = "None of the gateways without cluster is online."
		}
		problems = append(problems, found(store.ProblemKey{Kind: ClusterDown, Cluster: cluster}, message))
	}
	return problems
}

func gateways(o Observation) []store.FoundProblem {
	var problems []store.FoundProblem
	for _, g := range o.Gateways {
		add := func(is bool, kind, what string) {
			if is {
				key := store.ProblemKey{Kind: kind, Cluster: g.Cluster, Object: g.Name}
				problems = append(problems, found(key, fmt.Sprintf("The gateway %s %s.", g.Name, what)))
			}
		}
		add(!g.Online && !g.Ephemeral && g.Silence < forgottenAfter, GatewayOffline, "does not report any more")
		add(g.Online && g.ConfigurationRefused, ConfigurationRefused, "refused the last configuration and keeps the one before")
		add(g.Online && g.Saturated, GatewaySaturated, "is saturated: requests wait")
		add(g.Online && g.UpgradeNeeded, UpgradeNeeded, "runs an older version of Soaig than the control plane")
	}
	return problems
}

func services(o Observation) []store.FoundProblem {
	var problems []store.FoundProblem
	for _, s := range o.Services {
		key := store.ProblemKey{Kind: ServiceFailing, Workspace: s.Workspace, Object: s.Name}
		switch {
		case s.Targets > 0 && s.UnhealthyTargets == s.Targets:
			problems = append(problems, found(key, fmt.Sprintf("All %d targets of the service %s fail their health checks.", s.Targets, s.Name)))
		case s.Errors >= minServiceErrors && s.Errors*2 >= s.Requests:
			problems = append(problems, found(key, fmt.Sprintf("The service %s failed %d of its last %d requests.", s.Name, s.Errors, s.Requests)))
		}
	}
	return problems
}

type route struct{ workspace, name string }

// attacked is what the hours say of a route.
type attacked struct {
	// recent covers the current hour, before the others.
	recent, notRefused uint64
	before             map[time.Time]uint64
}

func attacks(o Observation) []store.FoundProblem {
	since := o.Now.Add(-hourStart).Truncate(time.Hour)
	routes := map[route]*attacked{}
	for _, count := range o.Attacks {
		key := route{count.Workspace, count.Route}
		if routes[key] == nil {
			routes[key] = &attacked{before: map[time.Time]uint64{}}
		}
		routes[key].add(count, since)
	}
	var problems []store.FoundProblem
	for _, key := range slices.SortedFunc(maps.Keys(routes), func(x, y route) int {
		return cmp.Or(cmp.Compare(x.workspace, y.workspace), cmp.Compare(x.name, y.name))
	}) {
		about := func(kind string) store.ProblemKey {
			return store.ProblemKey{Kind: kind, Workspace: key.workspace, Object: key.name}
		}
		if seen := routes[key]; seen.isWave() {
			problems = append(problems, found(about(AttackWave),
				fmt.Sprintf("The route %s received %d suspicious requests within the hour, far more than usual.", key.name, seen.recent)))
		}
		if seen := routes[key]; seen.notRefused >= minNotRefused {
			problems = append(problems, found(about(AttacksNotRefused),
				fmt.Sprintf("The route %s let %d suspicious requests through within the hour: its protection only detects.", key.name, seen.notRefused)))
		}
	}
	return problems
}

func (a *attacked) add(count Attacks, since time.Time) {
	if count.Hour.Before(since) {
		a.before[count.Hour] += count.Requests
		return
	}
	a.recent += count.Requests
	if !count.Refused {
		a.notRefused += count.Requests
	}
}

func (a *attacked) isWave() bool {
	return a.recent >= minWave && a.recent >= waveFactor*a.usual()
}

// usual is the median of the hours before. The gateways do not report the quiet ones.
func (a *attacked) usual() uint64 {
	if len(a.before) <= hoursBefore/2 {
		return 0
	}
	counts := slices.Sorted(maps.Values(a.before))
	return counts[len(counts)-hoursBefore/2-1]
}

func bans(o Observation) []store.FoundProblem {
	var problems []store.FoundProblem
	for _, workspace := range slices.Sorted(maps.Keys(o.Bans)) {
		if count := o.Bans[workspace]; count >= manyBans {
			problems = append(problems, found(store.ProblemKey{Kind: ManyBans, Workspace: workspace},
				fmt.Sprintf("%d addresses are banned in the workspace %s.", count, workspace)))
		}
	}
	return problems
}

func budgets(o Observation) []store.FoundProblem {
	// A consumer may have several budgets: the fullest one counts.
	shares := map[route]float64{}
	for _, budget := range o.Budgets {
		if budget.Limit > 0 {
			key := route{budget.Workspace, budget.Consumer}
			shares[key] = max(shares[key], budget.Used/budget.Limit)
		}
	}
	var problems []store.FoundProblem
	for key, share := range shares {
		if share >= nearlyUsed {
			problems = append(problems, found(store.ProblemKey{Kind: BudgetNearlyUsed, Workspace: key.workspace, Object: key.name},
				fmt.Sprintf("The consumer %s used %.0f%% of a token budget.", key.name, min(share, 1)*100)))
		}
	}
	return problems
}

// owner names the budget in a problem, and says whose calls it covers.
func (b CostBudget) owner() (object, who string) {
	switch {
	case !b.EachConsumer:
		return b.Name, ""
	case b.Consumer == "":
		return b.Name, " without consumer"
	default:
		return b.Name + "/" + b.Consumer, " of the consumer " + b.Consumer
	}
}

// costBudgets keeps the first warning once the budget is spent: an email that says that it
// has ended would mislead.
func costBudgets(o Observation) []store.FoundProblem {
	var problems []store.FoundProblem
	for _, b := range o.CostBudgets {
		object, who := b.owner()
		add := func(is bool, kind, format string, args ...any) {
			if is {
				key := store.ProblemKey{Kind: kind, Workspace: b.Workspace, Object: object}
				problems = append(problems, found(key, fmt.Sprintf(format, args...)))
			}
		}
		effect := "The calls still pass."
		if b.Blocks {
			effect = "The gateways refuse the calls until the end of the month."
		}
		add(b.Spent >= b.Budget*b.AlertAt, CostBudgetNearlySpent, "The calls%s spent %.0f%% or more of the budget %s for this month.", who, b.AlertAt*100, b.Name)
		add(b.Spent >= b.Budget, CostBudgetSpent, "The calls%s spent the budget %s of %.2f %s for this month. %s", who, b.Name, b.Budget, b.Currency, effect)
	}
	return problems
}

func certificates(o Observation) []store.FoundProblem {
	var problems []store.FoundProblem
	for _, c := range o.Certificates {
		if c.Client != "" {
			problems = append(problems, clientCertificate(o.Now, c)...)
			continue
		}
		if c.Service != "" {
			problems = append(problems, serverCertificate(o.Now, c)...)
			continue
		}
		about := func(kind string) store.ProblemKey {
			return store.ProblemKey{Kind: kind, Workspace: c.Workspace, Object: c.Host}
		}
		switch left := c.NotAfter.Sub(o.Now); {
		case c.NotAfter.IsZero():
		case left <= 0:
			problems = append(problems, found(about(CertificateExpired), fmt.Sprintf("The certificate of %s has expired: its clients cannot connect in HTTPS.", c.Host)))
		case left < expiresSoon && !c.Automatic:
			problems = append(problems, found(about(CertificateExpiring), fmt.Sprintf("The certificate of %s expires on %s.", c.Host, c.NotAfter.UTC().Format(time.DateOnly))))
		}
		if c.Failing {
			problems = append(problems, found(about(CertificateNotIssued), fmt.Sprintf("No new certificate could be obtained for %s. The settings of its workspace say why.", c.Host)))
		}
	}
	return problems
}

func clientCertificate(now time.Time, c Certificate) []store.FoundProblem {
	kind, says := expiry(now, Lifetime{Start: c.NotBefore, End: c.NotAfter})
	if kind == "" {
		return nil
	}
	if c.Issued {
		return []store.FoundProblem{found(store.ProblemKey{Kind: kind, Workspace: c.Workspace, Object: "certificate of the client " + c.Client},
			fmt.Sprintf("The certificate given to the client %s %s. The gateways refuse it after this date: create another one, or delete it if the client left.", c.Client, says))}
	}
	// The object is apart from the hosts: a certificate may have the name of one.
	return []store.FoundProblem{found(store.ProblemKey{Kind: kind, Workspace: c.Workspace, Object: "client certificate " + c.Client},
		fmt.Sprintf("The client certificate %s %s. The services that check it refuse the gateways after this date.", c.Client, says))}
}

func serverCertificate(now time.Time, c Certificate) []store.FoundProblem {
	kind, says := expiry(now, Lifetime{Start: c.NotBefore, End: c.NotAfter})
	if kind == "" {
		return nil
	}
	return []store.FoundProblem{found(store.ProblemKey{Kind: kind, Workspace: c.Workspace, Object: "certificate of the service " + c.Service},
		fmt.Sprintf("The certificate given to the server of %s %s. The gateways refuse to call it after this date: create another one, and install it.", c.Service, says))}
}

// expiry returns the kind of problem of a certificate, empty when there is none, and what
// its message says.
func expiry(now time.Time, life Lifetime) (kind, says string) {
	date := life.End.UTC().Format(time.DateOnly)
	switch left := life.End.Sub(now); {
	case left <= 0:
		return CertificateExpired, "expired on " + date
	case left < min(expiresSoon, life.End.Sub(life.Start)/lastPart):
		return CertificateExpiring, "expires on " + date
	default:
		return "", ""
	}
}

// earliest keeps the certificate that expires first for each key: the gateways of a cluster
// have the same ones, and one of them may have missed the replacement.
func earliest(known map[store.ProblemKey]Lifetime, key store.ProblemKey, life Lifetime) {
	if first, ok := known[key]; !ok || life.End.Before(first.End) {
		known[key] = life
	}
}

func expiries(o Observation, known map[store.ProblemKey]Lifetime, message func(key store.ProblemKey, says string) string) []store.FoundProblem {
	var problems []store.FoundProblem
	for key, life := range known {
		if kind, says := expiry(o.Now, life); kind != "" {
			key.Kind = kind
			problems = append(problems, found(key, message(key, says)))
		}
	}
	return problems
}

func fileCertificates(o Observation) []store.FoundProblem {
	known := map[store.ProblemKey]Lifetime{}
	for _, c := range o.FileCertificates {
		earliest(known, store.ProblemKey{Cluster: c.Cluster, Object: c.Host}, Lifetime{End: c.NotAfter})
	}
	return expiries(o, known, func(key store.ProblemKey, says string) string {
		return fmt.Sprintf("The certificate of %s, in the files of a gateway, %s.", key.Object, says)
	})
}

// gatewayCertificates looks at the ones that link the gateways to the control plane. A
// gateway that is offline only counts when its certificate explains it.
func gatewayCertificates(o Observation) []store.FoundProblem {
	known := map[store.ProblemKey]Lifetime{}
	for _, g := range o.Gateways {
		if g.Certificate == nil || g.Silence >= forgottenAfter || !g.Online && g.Certificate.End.After(o.Now) {
			continue
		}
		earliest(known, certificateOwner(g), *g.Certificate)
	}
	return expiries(o, known, func(key store.ProblemKey, says string) string {
		return fmt.Sprintf("The certificate that links %s to the control plane %s. Without it, no change of the configuration arrives.", ownerName(key), says)
	})
}

// certificateOwner is the gateway, or its cluster for ephemeral ones: they share one certificate.
func certificateOwner(g Gateway) store.ProblemKey {
	if g.Ephemeral {
		return store.ProblemKey{Cluster: g.Cluster}
	}
	return store.ProblemKey{Cluster: g.Cluster, Object: g.Name}
}

func ownerName(key store.ProblemKey) string {
	if key.Object == "" {
		return "the cluster " + key.Cluster
	}
	return "the gateway " + key.Object
}

// replacedCertificates tells which gateways could not connect again without the certificate
// that they renewed.
func replacedCertificates(o Observation) []store.FoundProblem {
	known := map[store.ProblemKey]Lifetime{}
	for _, g := range o.Gateways {
		if g.Online && g.ReplacedCertificateEnd != nil && !g.ReplacedCertificateEnd.After(o.Now) {
			earliest(known, certificateOwner(g), Lifetime{End: *g.ReplacedCertificateEnd})
		}
	}
	var problems []store.FoundProblem
	for key, life := range known {
		who := ownerName(key)
		key.Kind = ReplacedCertificateExpired
		problems = append(problems, found(key, fmt.Sprintf(
			"The certificate given to %s expired on %s. It works with the one that it renewed, but cannot connect again if it loses the folder that keeps it. Give it a new certificate.",
			who, life.End.UTC().Format(time.DateOnly))))
	}
	return problems
}

func controlPlaneCertificate(o Observation) []store.FoundProblem {
	if o.ControlPlaneCertificate == nil {
		return nil
	}
	kind, says := expiry(o.Now, *o.ControlPlaneCertificate)
	if kind == "" {
		return nil
	}
	return []store.FoundProblem{found(store.ProblemKey{Kind: ControlPlaneCertificate},
		fmt.Sprintf("The certificate of the control plane %s. Without it, no gateway receives a change of the configuration.", says))}
}

func platform(o Observation) []store.FoundProblem {
	var problems []store.FoundProblem
	if o.WrongPasswords >= manyWrongPasswords {
		problems = append(problems, found(store.ProblemKey{Kind: WrongPasswords},
			fmt.Sprintf("%d wrong passwords were given to the control plane in %d minutes.", o.WrongPasswords, int(signalWindow.Minutes()))))
	}
	for _, name := range o.RefusedGateways {
		problems = append(problems, found(store.ProblemKey{Kind: GatewayRefused, Object: name},
			fmt.Sprintf("The gateway %s tries to connect and is refused.", name)))
	}
	for _, name := range o.Administrators {
		problems = append(problems, found(store.ProblemKey{Kind: AdministratorAdded, Object: name},
			fmt.Sprintf("%s received the rights of an administrator.", name)))
	}
	return problems
}
