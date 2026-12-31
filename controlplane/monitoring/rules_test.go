package monitoring_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/monitoring"
)

var now = time.Date(2026, 1, 1, 12, 30, 0, 0, time.UTC)

// kindsOf lists what the rules find, as kind:workspace:cluster:object.
func kindsOf(o monitoring.Observation) []string {
	if o.Now.IsZero() {
		o.Now = now
	}
	found := []string{}
	for _, p := range monitoring.Detect(o) {
		found = append(found, strings.Join([]string{p.Kind, p.Workspace, p.Cluster, p.Object}, ":"))
	}
	slices.Sort(found)
	return found
}

func check(t *testing.T, name string, o monitoring.Observation, want ...string) {
	t.Helper()
	if got := kindsOf(o); !slices.Equal(got, want) {
		t.Errorf("%s: got %v, want %v", name, got, want)
	}
}

func TestQuietFleet(t *testing.T) {
	check(t, "nothing", monitoring.Observation{})
	check(t, "a healthy gateway", monitoring.Observation{Gateways: []monitoring.Gateway{{Name: "a", Online: true}}})
}

func TestGateways(t *testing.T) {
	up := monitoring.Gateway{Name: "up", Cluster: "shop", Online: true}
	down := monitoring.Gateway{Name: "down", Cluster: "shop", Silence: time.Minute}
	pod := monitoring.Gateway{Name: "pod", Cluster: "shop", Silence: time.Minute, Ephemeral: true}
	removed := monitoring.Gateway{Name: "removed", Cluster: "shop", Silence: 25 * time.Hour}
	fleet := func(gateways ...monitoring.Gateway) monitoring.Observation {
		return monitoring.Observation{Gateways: gateways}
	}
	check(t, "one of two", fleet(up, down), "gateway_offline::shop:down")
	check(t, "a replaced pod", fleet(up, pod))
	check(t, "a whole cluster", fleet(pod, down), "cluster_down::shop:", "gateway_offline::shop:down")
	check(t, "a removed gateway", fleet(removed))
	check(t, "no cluster", fleet(monitoring.Gateway{Name: "g", Silence: time.Minute}), "cluster_down:::", "gateway_offline:::g")

	ill := monitoring.Gateway{Name: "ill", Saturated: true, ConfigurationRefused: true, UpgradeNeeded: true}
	silent := ill
	silent.Name, silent.Silence = "silent", 25*time.Hour
	ill.Online = true
	check(t, "states of an online gateway", fleet(ill, silent),
		"configuration_refused:::ill", "gateway_saturated:::ill", "upgrade_needed:::ill")
}

func TestServices(t *testing.T) {
	check(t, "services", monitoring.Observation{Services: []monitoring.Service{
		{Workspace: "w", Name: "fine", Requests: 100, Errors: 10},
		{Workspace: "w", Name: "rare", Requests: 1, Errors: 1},
		{Workspace: "w", Name: "failing", Requests: 10, Errors: 5},
		{Workspace: "w", Name: "weak", Targets: 2, UnhealthyTargets: 1},
		{Workspace: "w", Name: "dead", Targets: 2, UnhealthyTargets: 2},
	}}, "service_failing:w::dead", "service_failing:w::failing")
}

func hours(route string, refused bool, perHour ...uint64) []monitoring.Attacks {
	var counts []monitoring.Attacks
	for ago, requests := range perHour {
		hour := now.Truncate(time.Hour).Add(-time.Duration(ago) * time.Hour)
		counts = append(counts, monitoring.Attacks{Workspace: "w", Route: route, Hour: hour, Refused: refused, Requests: requests})
	}
	return counts
}

func TestAttackWaves(t *testing.T) {
	usual := slices.Repeat([]uint64{50}, 22)
	for name, test := range map[string]struct {
		counts []monitoring.Attacks
		want   []string
	}{
		"few":                 {hours("r", true, 99), nil},
		"sudden":              {hours("r", true, 100), []string{"attack_wave:w::r"}},
		"usual":               {hours("r", true, slices.Concat([]uint64{200}, usual)...), nil},
		"far more than usual": {hours("r", true, slices.Concat([]uint64{250}, usual)...), []string{"attack_wave:w::r"}},
		"for hours":           {hours("r", true, 500, 500, 500, 500), []string{"attack_wave:w::r"}},
		"over":                {hours("r", true, 0, 500), nil},
		"let through":         {hours("r", false, 20), []string{"attacks_not_refused:w::r"}},
		"rarely let through":  {hours("r", false, 19, 500), nil},
		"two routes":          {append(hours("b", true, 100), hours("a", true, 100)...), []string{"attack_wave:w::a", "attack_wave:w::b"}},
	} {
		check(t, name, monitoring.Observation{Attacks: test.counts}, test.want...)
	}
	// Five minutes after the hour, a wave of the hour before still counts.
	early := monitoring.Observation{Now: now.Truncate(time.Hour).Add(5 * time.Minute), Attacks: hours("r", true, 0, 500)}
	check(t, "at the start of an hour", early, "attack_wave:w::r")
}

func TestBansAndBudgets(t *testing.T) {
	check(t, "bans", monitoring.Observation{Bans: map[string]int{"calm": 9, "hit": 10}}, "many_bans:hit::")
	check(t, "budgets", monitoring.Observation{Budgets: []monitoring.Budget{
		{Workspace: "w", Consumer: "ada", Used: 95, Limit: 100},
		{Workspace: "w", Consumer: "ada", Used: 1, Limit: 100},
		{Workspace: "w", Consumer: "bob", Used: 89, Limit: 100},
		{Workspace: "w", Consumer: "eve", Used: 1},
	}}, "budget_nearly_used:w::ada")
}

func TestCostBudgets(t *testing.T) {
	budget := func(name string, spent float64, blocks bool) monitoring.CostBudget {
		return monitoring.CostBudget{Workspace: "w", Name: name, Currency: "EUR", Spent: spent, Budget: 10, AlertAt: 0.8, Blocks: blocks}
	}
	o := monitoring.Observation{CostBudgets: []monitoring.CostBudget{
		budget("calm", 7.9, true), budget("near", 8, true), budget("over", 10, false), budget("shut", 12, true),
	}}
	check(t, "budgets", o, "cost_budget_nearly_spent:w::near", "cost_budget_nearly_spent:w::over", "cost_budget_nearly_spent:w::shut",
		"cost_budget_spent:w::over", "cost_budget_spent:w::shut")
	for _, p := range monitoring.Detect(o) {
		if p.Kind == monitoring.CostBudgetSpent && strings.Contains(p.Message, "refuse") != (p.Object == "shut") {
			t.Errorf("%s: %s", p.Object, p.Message)
		}
	}
}

func TestCostBudgetsOfEachConsumer(t *testing.T) {
	budget := func(consumer string, spent float64) monitoring.CostBudget {
		return monitoring.CostBudget{
			Workspace: "w", Name: "ai", Currency: "EUR", Spent: spent, Budget: 10, AlertAt: 1, Blocks: true, EachConsumer: true, Consumer: consumer,
		}
	}
	o := monitoring.Observation{CostBudgets: []monitoring.CostBudget{budget("ann", 10), budget("bob", 9), budget("", 11)}}
	check(t, "budgets", o, "cost_budget_nearly_spent:w::ai", "cost_budget_nearly_spent:w::ai/ann", "cost_budget_spent:w::ai", "cost_budget_spent:w::ai/ann")
	for _, p := range monitoring.Detect(o) {
		if says := map[string]string{"ai": "calls without consumer", "ai/ann": "calls of the consumer ann"}[p.Object]; !strings.Contains(p.Message, says) {
			t.Errorf("%s: %s", p.Object, p.Message)
		}
	}
}

func TestCertificates(t *testing.T) {
	expires := func(host string, in time.Duration, automatic bool) monitoring.Certificate {
		return monitoring.Certificate{Workspace: "w", Host: host, NotAfter: now.Add(in), Automatic: automatic}
	}
	failing := expires("failing", 48*time.Hour, true)
	failing.Failing = true
	check(t, "certificates", monitoring.Observation{Certificates: []monitoring.Certificate{
		expires("fine", 15*24*time.Hour, false), expires("soon", 13*24*time.Hour, false), expires("over", 0, false),
		expires("short", 48*time.Hour, true), expires("late", -time.Hour, true), failing,
		{Workspace: "w", Host: "awaited", Automatic: true}, {Workspace: "w", Host: "refused", Automatic: true, Failing: true},
	}}, "certificate_expired:w::late", "certificate_expired:w::over", "certificate_expiring:w::soon",
		"certificate_not_issued:w::failing", "certificate_not_issued:w::refused")
}

func TestFileCertificates(t *testing.T) {
	in := func(cluster, host string, left time.Duration) monitoring.FileCertificate {
		return monitoring.FileCertificate{Cluster: cluster, Host: host, NotAfter: now.Add(left)}
	}
	check(t, "files", monitoring.Observation{FileCertificates: []monitoring.FileCertificate{
		in("eu", "fine", 15*24*time.Hour), in("eu", "soon", time.Hour), in("eu", "soon", 48*time.Hour), in("us", "soon", 300*24*time.Hour),
		// One gateway missed the replacement.
		in("", "over", 300*24*time.Hour), in("", "over", -time.Hour),
	}}, "certificate_expired:::over", "certificate_expiring::eu:soon")
}

func TestGatewayCertificates(t *testing.T) {
	gateway := func(name, cluster string, ephemeral bool, silence, left time.Duration) monitoring.Gateway {
		return monitoring.Gateway{
			Name: name, Cluster: cluster, Ephemeral: ephemeral, Silence: silence, Online: silence < time.Minute, Certificate: &monitoring.Lifetime{Start: now.Add(left - 365*24*time.Hour), End: now.Add(left)},
		}
	}
	o := monitoring.Observation{Gateways: []monitoring.Gateway{
		gateway("fine", "", false, 0, 15*24*time.Hour), gateway("soon", "", false, 0, time.Hour), {Name: "pod", Online: true},
		gateway("eu.a", "eu", true, 0, time.Hour), gateway("eu.b", "eu", true, 0, 2*time.Hour),
		// Stopped before its certificate was replaced.
		gateway("us.a", "us", true, time.Hour, time.Hour), gateway("us.b", "us", true, 0, 300*24*time.Hour),
		gateway("cut", "", false, time.Hour, -time.Hour), gateway("forgotten", "", false, 25*time.Hour, -time.Hour),
	}}
	check(t, "gateways", o, "certificate_expired:::cut", "certificate_expiring:::soon", "certificate_expiring::eu:", "gateway_offline:::cut")
	for _, p := range monitoring.Detect(o) {
		if p.Cluster == "eu" && !strings.HasPrefix(p.Message, "The certificate that links the cluster eu to the control plane expires on ") {
			t.Error(p.Message)
		}
	}
}

func TestReplacedCertificates(t *testing.T) {
	gateway := func(name, cluster string, online bool, left time.Duration) monitoring.Gateway {
		return monitoring.Gateway{Name: name, Cluster: cluster, Ephemeral: cluster != "", Online: online, ReplacedCertificateEnd: new(now.Add(left))}
	}
	o := monitoring.Observation{Gateways: []monitoring.Gateway{
		gateway("fine", "", true, time.Hour), gateway("over", "", true, -time.Hour), {Name: "first", Online: true},
		gateway("eu.a", "eu", true, -time.Hour), gateway("eu.b", "eu", true, -48*time.Hour),
	}}
	check(t, "replaced", o, "replaced_certificate_expired:::over", "replaced_certificate_expired::eu:")
	for _, p := range monitoring.Detect(o) {
		if p.Severity != "info" || p.Cluster == "eu" && !strings.Contains(p.Message, "the cluster eu expired on "+now.Add(-48*time.Hour).UTC().Format(time.DateOnly)) {
			t.Errorf("%+v", p)
		}
	}
	silent := gateway("silent", "", false, -time.Hour)
	silent.Silence = time.Hour
	check(t, "silent", monitoring.Observation{Gateways: []monitoring.Gateway{silent}}, "cluster_down:::", "gateway_offline:::silent")
}

// One that is replaced every few days is not a problem from its first day.
func TestShortCertificates(t *testing.T) {
	for days, left := range map[int]time.Duration{1: 8, 10: 80, 30: 240, 42: 336, 3650: 336} {
		lasting := func(left time.Duration) monitoring.Observation {
			end := now.Add(left)
			return monitoring.Observation{ControlPlaneCertificate: &monitoring.Lifetime{Start: end.AddDate(0, 0, -days), End: end}}
		}
		check(t, "far", lasting(left*time.Hour))
		check(t, "soon", lasting(left*time.Hour-time.Second), "control_plane_certificate:::")
	}
}

func TestControlPlaneCertificate(t *testing.T) {
	check(t, "far", monitoring.Observation{ControlPlaneCertificate: &monitoring.Lifetime{End: now.Add(15 * 24 * time.Hour)}})
	check(t, "soon", monitoring.Observation{ControlPlaneCertificate: &monitoring.Lifetime{End: now.Add(time.Hour)}}, "control_plane_certificate:::")
	if !monitoring.OfPlatform(monitoring.ControlPlaneCertificate) {
		t.Error("it is for the administrators only")
	}
}

func TestControlPlane(t *testing.T) {
	check(t, "a forgotten password", monitoring.Observation{WrongPasswords: 9})
	check(t, "all", monitoring.Observation{WrongPasswords: 10, RefusedGateways: []string{"old"}, Administrators: []string{"user ada"}},
		"administrator_added:::user ada", "gateway_refused:::old", "wrong_passwords:::")
}

func TestKinds(t *testing.T) {
	if monitoring.Family(monitoring.ClusterDown) != "stability" || monitoring.Family("later") != "" {
		t.Error("wrong family")
	}
	for kind, want := range map[string]bool{monitoring.ClusterDown: false, monitoring.WrongPasswords: true, "later": true} {
		if monitoring.OfPlatform(kind) != want {
			t.Errorf("%s: want %v", kind, want)
		}
	}
	if !monitoring.IsSeverity("info") || monitoring.IsSeverity("bad") {
		t.Error("wrong severities")
	}
	if !monitoring.AtLeast("critical", "warning") || monitoring.AtLeast("info", "warning") {
		t.Error("wrong order")
	}
	items := []string{"info", "critical", "warning"}
	monitoring.SortBySeverity(items, func(s string) string { return s })
	if !slices.Equal(items, []string{"critical", "warning", "info"}) {
		t.Errorf("got %v", items)
	}
}

func TestClientCertificates(t *testing.T) {
	expires := func(name string, in time.Duration) monitoring.Certificate {
		return monitoring.Certificate{Workspace: "w", Client: name, NotAfter: now.Add(in)}
	}
	check(t, "client certificates", monitoring.Observation{Certificates: []monitoring.Certificate{
		expires("fine", 15*24*time.Hour), expires("soon", 13*24*time.Hour), expires("over", 0),
	}}, "certificate_expired:w::client certificate over", "certificate_expiring:w::client certificate soon")

	issued := func(name string, life, left time.Duration) monitoring.Certificate {
		return monitoring.Certificate{Workspace: "w", Client: name, Issued: true, NotBefore: now.Add(left - life), NotAfter: now.Add(left)}
	}
	check(t, "certificates of the clients", monitoring.Observation{Certificates: []monitoring.Certificate{
		issued("short", 3*24*time.Hour, 2*24*time.Hour), issued("soon", 90*24*time.Hour, 13*24*time.Hour), issued("over", 24*time.Hour, 0),
	}}, "certificate_expired:w::certificate of the client over", "certificate_expiring:w::certificate of the client soon")

	served := func(name string, life, left time.Duration) monitoring.Certificate {
		return monitoring.Certificate{Workspace: "w", Service: name, NotBefore: now.Add(left - life), NotAfter: now.Add(left)}
	}
	check(t, "certificates of the services", monitoring.Observation{Certificates: []monitoring.Certificate{
		served("fine", 365*24*time.Hour, 15*24*time.Hour), served("soon", 365*24*time.Hour, 13*24*time.Hour), served("over", 24*time.Hour, 0),
	}}, "certificate_expired:w::certificate of the service over", "certificate_expiring:w::certificate of the service soon")
}
