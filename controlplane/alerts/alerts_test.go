package alerts_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/alerts"
	"github.com/soaig-org/soaig-core/controlplane/monitoring"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

var began = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

func problem(kind, severity, workspace, cluster, message string) store.Problem {
	return store.Problem{
		ProblemKey: store.ProblemKey{Kind: kind, Workspace: workspace, Cluster: cluster}, Severity: severity, Message: message,
		FirstSeenAt: began, LastSeenAt: began.Add(5 * time.Minute),
	}
}

var (
	failing  = problem(monitoring.ServiceFailing, "critical", "shop", "", "The service orders fails.")
	budget   = problem(monitoring.BudgetNearlyUsed, "info", "shop", "", "The consumer ann used 95% of a token budget.")
	bank     = problem(monitoring.ServiceFailing, "critical", "bank", "", "The service loans fails.")
	down     = problem(monitoring.ClusterDown, "critical", "", "shops", "No gateway of the cluster shops is online.")
	alone    = problem(monitoring.GatewayOffline, "warning", "", "", "The gateway g1 does not report any more.")
	password = problem(monitoring.WrongPasswords, "warning", "", "", "12 wrong passwords.")
)

func written(news store.News) []string {
	news.Clusters = []store.Cluster{{Name: "shops", SnapshotCluster: config.SnapshotCluster{Workspaces: []string{"shop"}}}}
	var lines []string
	for _, email := range alerts.Write(news, "") {
		lines = append(lines, email.Recipient+" "+email.Subject)
	}
	return lines
}

func TestWhoReceivesWhat(t *testing.T) {
	everything := []store.Problem{budget, alone, failing, bank, down, password}
	for name, test := range map[string]struct {
		lists []store.Alerts
		news  store.News
		want  []string
	}{
		"nobody":    {nil, store.News{Opened: everything}, nil},
		"everybody": {[]store.Alerts{{Addresses: []string{"a@x"}, MinSeverity: "info"}}, store.News{Opened: everything}, []string{"a@x [Soaig] 6 problems, the worst is critical"}},
		"a workspace": {
			[]store.Alerts{{Workspace: "shop", Addresses: []string{"a@x"}, MinSeverity: "info"}}, store.News{Opened: everything},
			[]string{"a@x [Soaig] 4 problems, the worst is critical"},
		},
		"a severity": {
			[]store.Alerts{{Workspace: "shop", Addresses: []string{"a@x"}, MinSeverity: "critical"}}, store.News{Opened: []store.Problem{budget, failing}},
			[]string{"a@x [Soaig] CRITICAL: The service orders fails."},
		},
		"not concerned": {[]store.Alerts{{Workspace: "bank", Addresses: []string{"a@x"}, MinSeverity: "info"}}, store.News{Opened: []store.Problem{failing, down, password}}, nil},
		"the end": {
			[]store.Alerts{{Workspace: "shop", Addresses: []string{"a@x"}, MinSeverity: "info"}},
			store.News{Opened: []store.Problem{budget}, Ended: []store.Problem{failing}},
			[]string{"a@x [Soaig] INFO: The consumer ann used 95% of a token budget.", "a@x [Soaig] Ended: The service orders fails."},
		},
		"two lists": {
			[]store.Alerts{{Addresses: []string{"b@x", "a@x"}, MinSeverity: "critical"}, {Workspace: "shop", Addresses: []string{"a@x"}, MinSeverity: "info"}},
			store.News{Ended: []store.Problem{failing, budget}},
			[]string{"a@x [Soaig] 2 problems ended", "b@x [Soaig] Ended: The service orders fails."},
		},
	} {
		if got := written(test.news); len(got) != 0 {
			t.Errorf("%s: %q without a list", name, got)
		}
		test.news.Alerts = test.lists
		if got := written(test.news); !slices.Equal(got, test.want) {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

func TestBody(t *testing.T) {
	lists := []store.Alerts{{Addresses: []string{"a@x"}, MinSeverity: "info"}}
	emails := alerts.Write(store.News{Opened: []store.Problem{alone, down, failing}, Ended: []store.Problem{failing}, Alerts: lists}, "https://soaig.example.com/portal/")
	const opened = `CRITICAL in the cluster shops
No gateway of the cluster shops is online.
Since 2026-01-01 10:00 UTC.

CRITICAL in the workspace shop
The service orders fails.
Since 2026-01-01 10:00 UTC.

WARNING
The gateway g1 does not report any more.
Since 2026-01-01 10:00 UTC.

Portal: https://soaig.example.com/portal/

This address`
	if !strings.HasPrefix(emails[0].Body, opened) {
		t.Errorf("%s", emails[0].Body)
	}
	if !strings.Contains(emails[1].Body, "From 2026-01-01 10:00 UTC to 2026-01-01 10:05 UTC.") {
		t.Errorf("%s", emails[1].Body)
	}
	long := alerts.Write(store.News{Opened: slices.Repeat([]store.Problem{alone}, 60), Alerts: lists}, "")[0].Body
	if strings.Count(long, "WARNING") != 50 || !strings.Contains(long, "And 10 more.") || strings.Contains(long, "Portal") {
		t.Errorf("%s", long)
	}
}

func TestWelcome(t *testing.T) {
	if got := alerts.Welcome("shop", "warning"); !strings.Contains(got.Subject, "workspace shop") || !strings.Contains(got.Body, "severity: warning") {
		t.Errorf("%+v", got)
	}
	if got := alerts.Welcome("", "info"); !strings.Contains(got.Subject, "every workspace") {
		t.Errorf("%+v", got)
	}
}

// waiting is a queue that fails on demand.
type waiting struct {
	emails                          []store.Email
	deleted                         []int64
	writeError, takeError, delError error
}

func (w *waiting) WriteEmails(_ context.Context, write func(store.News) []store.Email) error {
	write(store.News{})
	return w.writeError
}

func (w *waiting) TakeEmail(context.Context) (store.Email, error) {
	if w.takeError != nil {
		return store.Email{}, w.takeError
	}
	if len(w.emails) == 0 {
		return store.Email{}, store.ErrNotFound
	}
	email := w.emails[0]
	w.emails = w.emails[1:]
	return email, nil
}

func (w *waiting) DeleteEmail(_ context.Context, id int64) error {
	w.deleted = append(w.deleted, id)
	return w.delError
}

func run(t *testing.T, w *waiting, length time.Duration, send func(context.Context, store.Email) error) string {
	t.Helper()
	var logs strings.Builder
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithTimeout(t.Context(), length)
		defer stop()
		alerts.Sender{Store: w, Send: send, Logger: slog.New(slog.NewTextHandler(io.MultiWriter(&logs), nil))}.Run(ctx)
	})
	return logs.String()
}

func TestSenderGoesOnAfterAFailure(t *testing.T) {
	w := &waiting{emails: []store.Email{{ID: 1}, {ID: 2}, {ID: 3}}}
	logs := run(t, w, 11*time.Second, func(_ context.Context, email store.Email) error {
		if email.ID == 1 {
			return errors.New("refused")
		}
		return nil
	})
	if !slices.Equal(w.deleted, []int64{2, 3}) || strings.Count(logs, "refused") != 1 {
		t.Errorf("%v, %s", w.deleted, logs)
	}
}

func TestSenderWithoutDatabase(t *testing.T) {
	broken := errors.New("broken")
	for _, w := range []*waiting{{writeError: broken}, {takeError: broken}, {delError: broken, emails: []store.Email{{ID: 1}}}} {
		if logs := run(t, w, 6*time.Second, func(context.Context, store.Email) error { return nil }); !strings.Contains(logs, "broken") {
			t.Errorf("%s", logs)
		}
	}
}
