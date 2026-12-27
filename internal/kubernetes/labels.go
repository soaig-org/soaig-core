package kubernetes

import "slices"

// LabelSelector chooses objects by their labels. Every condition must be met.
type LabelSelector struct {
	MatchLabels      map[string]string `json:"matchLabels"`
	MatchExpressions []struct {
		Key      string   `json:"key"`
		Operator string   `json:"operator"`
		Values   []string `json:"values"`
	} `json:"matchExpressions"`
}

// Matches tells whether the selector chooses an object that has these labels.
func (s LabelSelector) Matches(labels map[string]string) bool {
	for key, wanted := range s.MatchLabels {
		if value, exists := labels[key]; !exists || value != wanted {
			return false
		}
	}
	for _, e := range s.MatchExpressions {
		value, exists := labels[e.Key]
		met := map[string]bool{
			"In":           exists && slices.Contains(e.Values, value),
			"NotIn":        !exists || !slices.Contains(e.Values, value),
			"Exists":       exists,
			"DoesNotExist": !exists,
		}
		if !met[e.Operator] {
			return false
		}
	}
	return true
}
