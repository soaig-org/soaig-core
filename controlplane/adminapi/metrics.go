package adminapi

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
)

// getMetrics answers in the text format of Prometheus. Like the list of the
// gateways, it only names the clusters that the caller may know.
func (s *server) getMetrics(w http.ResponseWriter, r *http.Request) error {
	nodes, err := s.visibleDataPlanes(r)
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
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = fmt.Fprint(w, "# HELP soaig_gateways_to_upgrade Online gateways that run an older Soaig than the control plane.\n"+
		"# TYPE soaig_gateways_to_upgrade gauge\n")
	for _, cluster := range slices.Sorted(maps.Keys(toUpgrade)) {
		_, _ = fmt.Fprintf(w, "soaig_gateways_to_upgrade{cluster=%q} %d\n", cluster, toUpgrade[cluster])
	}
	return nil
}
