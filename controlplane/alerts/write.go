package alerts

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/monitoring"
	"github.com/soaig-org/soaig-core/controlplane/store"
)

// maxListed keeps an email readable when a whole fleet falls.
const maxListed = 50

const footer = "\nThis address is in the alerts of Soaig, an API gateway. The administrators of the gateway can remove it.\n"

// Write returns at most two emails by person: what began, and what ended. Somebody who is
// in several lists receives each problem once.
func Write(news store.News, portal string) []store.Email {
	recipients := map[string]struct{}{}
	for _, list := range news.Alerts {
		for _, address := range list.Addresses {
			recipients[address] = struct{}{}
		}
	}
	var emails []store.Email
	for _, address := range slices.Sorted(maps.Keys(recipients)) {
		for _, part := range []struct {
			problems []store.Problem
			ended    bool
		}{{news.Opened, false}, {news.Ended, true}} {
			if wanted := wantedBy(address, part.problems, news); len(wanted) > 0 {
				emails = append(emails, store.Email{
					Recipient: address, Subject: subject(wanted, part.ended), Body: body(wanted, part.ended, portal),
				})
			}
		}
	}
	return emails
}

func wantedBy(address string, problems []store.Problem, news store.News) []store.Problem {
	var wanted []store.Problem
	for _, p := range problems {
		if slices.ContainsFunc(news.Alerts, func(list store.Alerts) bool {
			return slices.Contains(list.Addresses, address) && monitoring.AtLeast(p.Severity, list.MinSeverity) &&
				concerns(list.Workspace, p, news.Clusters)
		}) {
			wanted = append(wanted, p)
		}
	}
	monitoring.SortBySeverity(wanted, func(p store.Problem) string { return p.Severity })
	return wanted
}

// concerns follows the rights to read: the problems of a workspace are its own, and those
// of the gateways that serve it.
func concerns(workspace string, p store.Problem, clusters []store.Cluster) bool {
	switch {
	case workspace == "":
		return true
	case monitoring.OfPlatform(p.Kind):
		return false
	case p.Workspace != "" || p.Cluster == "":
		return p.Workspace == "" || p.Workspace == workspace
	default:
		return slices.ContainsFunc(clusters, func(c store.Cluster) bool {
			return c.Name == p.Cluster && slices.Contains(c.Workspaces, workspace)
		})
	}
}

func subject(problems []store.Problem, ended bool) string {
	switch {
	case len(problems) > 1 && ended:
		return fmt.Sprintf("[Soaig] %d problems ended", len(problems))
	case len(problems) > 1:
		return fmt.Sprintf("[Soaig] %d problems, the worst is %s", len(problems), problems[0].Severity)
	case ended:
		return "[Soaig] Ended: " + problems[0].Message
	default:
		return fmt.Sprintf("[Soaig] %s: %s", strings.ToUpper(problems[0].Severity), problems[0].Message)
	}
}

func body(problems []store.Problem, ended bool, portal string) string {
	var text strings.Builder
	for _, p := range problems[:min(len(problems), maxListed)] {
		about := ""
		if p.Workspace != "" {
			about = " in the workspace " + p.Workspace
		} else if p.Cluster != "" {
			about = " in the cluster " + p.Cluster
		}
		_, _ = fmt.Fprintf(&text, "%s%s\n%s\n", strings.ToUpper(p.Severity), about, p.Message)
		if ended {
			_, _ = fmt.Fprintf(&text, "From %s to %s.\n\n", clock(p.FirstSeenAt), clock(p.LastSeenAt))
		} else {
			_, _ = fmt.Fprintf(&text, "Since %s.\n\n", clock(p.FirstSeenAt))
		}
	}
	if more := len(problems) - maxListed; more > 0 {
		_, _ = fmt.Fprintf(&text, "And %d more.\n\n", more)
	}
	if portal != "" {
		text.WriteString("Portal: " + portal + "\n")
	}
	return text.String() + footer
}

func clock(at time.Time) string { return at.UTC().Format("2006-01-02 15:04 UTC") }

// Welcome tells somebody that they receive the problems of a workspace, or everything when
// it is empty. It also proves that the emails leave.
func Welcome(workspace, minSeverity string) store.Email {
	what := "of every workspace and of the control plane"
	if workspace != "" {
		what = "of the workspace " + workspace
	}
	return store.Email{
		Subject: "[Soaig] You receive the alerts " + what,
		Body: fmt.Sprintf("You receive an email when a problem %s begins, and another one when it ends.\nLowest severity: %s.\n%s",
			what, minSeverity, footer),
	}
}
