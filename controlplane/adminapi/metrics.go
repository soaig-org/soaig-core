package adminapi

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
)

// getMetrics answers in the text format of Prometheus. Like the list of the
// gateways, it only names the clusters that the caller may know.
func (s *server) getMetrics(w http.ResponseWriter, r *http.Request) error {
	nodes, err := s.visibleDataPlanes(r.Context())
	if err != nil {
		return err
	}
	toUpgrade := map[string]int{}
	for _, node := range nodes {
		// A cluster whose gateways are all current counts zero: its alert ends.
		count := toUpgrade[node.Cluster]
		if s.upgradeNeeded(node) {
			count++
		}
		toUpgrade[node.Cluster] = count
	}
	problems, err := s.visibleProblems(r.Context(), false)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = fmt.Fprint(w, "# HELP soaig_gateways_to_upgrade Online gateways that run an older Soaig than the control plane.\n"+
		"# TYPE soaig_gateways_to_upgrade gauge\n")
	for _, cluster := range slices.Sorted(maps.Keys(toUpgrade)) {
		_, _ = fmt.Fprintf(w, "soaig_gateways_to_upgrade{cluster=%q} %d\n", cluster, toUpgrade[cluster])
	}
	if s.Monitoring {
		writeProblems(w, problems)
	}
	return nil
}

// writeProblems counts the open problems. One that ends takes its line away, and its
// alert with it.
func writeProblems(w io.Writer, problems []problem) {
	type labels struct{ kind, severity, workspace, cluster string }
	counts := map[labels]int{}
	for _, p := range problems {
		counts[labels{p.Kind, p.Severity, p.Workspace, p.Cluster}]++
	}
	lines := make([]string, 0, len(counts))
	for l, count := range counts {
		lines = append(lines, fmt.Sprintf("soaig_problems{kind=%q,severity=%q,workspace=%q,cluster=%q} %d\n",
			l.kind, l.severity, l.workspace, l.cluster, count))
	}
	slices.Sort(lines)
	_, _ = fmt.Fprint(w, "# HELP soaig_problems Open problems that the monitoring found.\n# TYPE soaig_problems gauge\n",
		strings.Join(lines, ""))
}
