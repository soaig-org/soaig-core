package adminapi

import (
	"net/http"
	"strconv"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// auditFilter reads the parameters, and keeps the caller to what they may read.
func auditFilter(r *http.Request) (store.AuditFilter, error) {
	query := r.URL.Query()
	filter := store.AuditFilter{
		Workspace: query.Get("workspace"), Kind: query.Get("kind"), Name: query.Get("name"), Author: query.Get("author"),
	}
	if err := restrict(&filter, callerOf(r)); err != nil {
		return filter, err
	}
	if raw := query.Get("before"); raw != "" {
		before, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || before < 1 {
			return filter, &apiError{http.StatusBadRequest, "bad_request", "before must be the identifier of a change."}
		}
		filter.Before = before
	}
	return filter, nil
}

// restrict keeps a caller to the changes that they may read.
func restrict(filter *store.AuditFilter, c caller) error {
	filter.WorkspacesOnly = !c.Administrator
	filter.CurrentOnly = !c.ReadsAll()
	if filter.Workspace == "" && !c.ReadsAll() {
		return forbidden("Choose a workspace: you may not read all of them.")
	}
	if filter.Workspace != "" && c.In(filter.Workspace) == "" {
		return noWorkspace(filter.Workspace)
	}
	return nil
}

func (s *server) listChanges(w http.ResponseWriter, r *http.Request) error {
	filter, err := auditFilter(r)
	if err != nil {
		return err
	}
	limit, err := pageSize(r)
	if err != nil {
		return err
	}
	// One more than asked tells whether another page follows.
	filter.Limit = limit + 1
	entries, err := s.Store.Audit(r.Context(), filter)
	if err != nil {
		return err
	}
	page := map[string]any{}
	if len(entries) > limit {
		entries = entries[:limit]
		page["next"] = entries[limit-1].ID
	}
	page["items"] = entries
	reply(w, http.StatusOK, page)
	return nil
}
