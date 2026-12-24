package adminapi

import (
	"errors"
	"net/http"

	"github.com/soaig-org/soaig-core/internal/jq"
)

// tryFilter runs a filter of jq on an example: nothing is stored.
func (s *server) tryFilter(w http.ResponseWriter, r *http.Request) error {
	var trial jq.Trial
	if err := decode(r, &trial); err != nil {
		return err
	}
	outcome, err := jq.Try(r.Context(), trial)
	if errors.Is(err, jq.ErrMissing) {
		return &apiError{http.StatusServiceUnavailable, "filters_unavailable", "This control plane cannot run filters."}
	}
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, outcome)
	return nil
}
