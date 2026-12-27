package adminapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	defaultPageSize = 100
	maxPageSize     = 1000
)

// collection returns the kind of entity named by the URL.
func collection(r *http.Request) (config.Kind, error) {
	kind, ok := config.KindFromPlural(r.PathValue("collection"))
	if !ok {
		return "", notFound("This collection does not exist.")
	}
	return kind, nil
}

// writable returns the kind of entity named by the URL, when the caller may change it.
func (s *server) writable(r *http.Request) (config.Kind, error) {
	kind, err := collection(r)
	if err != nil {
		return "", err
	}
	return kind, s.refuseManaged(r, kind)
}

// render merges the metadata of an entity into its document.
func render(e config.Entity) map[string]any {
	document := map[string]any{}
	_ = json.Unmarshal(e.Spec, &document) // validated before it was stored
	document["id"] = e.ID
	document["workspace"] = e.Workspace
	document["created_at"] = e.CreatedAt
	document["updated_at"] = e.UpdatedAt
	return document
}

// pageSize reads the limit parameter.
func pageSize(r *http.Request) (int, error) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return defaultPageSize, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > maxPageSize {
		return 0, &apiError{http.StatusBadRequest, "bad_request", fmt.Sprintf("limit must be between 1 and %d.", maxPageSize)}
	}
	return limit, nil
}

func (s *server) listEntities(w http.ResponseWriter, r *http.Request) error {
	kind, err := collection(r)
	if err != nil {
		return err
	}
	limit, err := pageSize(r)
	if err != nil {
		return err
	}
	workspace := r.PathValue("workspace")
	if err := s.requireWorkspace(r.Context(), workspace); err != nil {
		return err
	}
	// One more than asked tells whether another page follows.
	entities, err := s.Store.List(r.Context(), workspace, kind, r.URL.Query().Get("after"), limit+1)
	if err != nil {
		return err
	}
	page := map[string]any{}
	if len(entities) > limit {
		entities = entities[:limit]
		page["next"] = entities[limit-1].Name
	}
	items := make([]map[string]any, len(entities))
	for i, e := range entities {
		items[i] = render(e)
	}
	page["items"] = items
	reply(w, http.StatusOK, page)
	return nil
}

// listProvided shows what the plugins bring, which the collections do not hold.
func (s *server) listProvided(w http.ResponseWriter, r *http.Request) error {
	workspace := r.PathValue("workspace")
	if err := s.requireWorkspace(r.Context(), workspace); err != nil {
		return err
	}
	entities, err := s.Store.Provided(r.Context(), workspace)
	if err != nil {
		return err
	}
	provided := map[string][]map[string]any{}
	for _, kind := range []config.Kind{config.KindService, config.KindRoute, config.KindPlugin} {
		provided[kind.Plural()] = []map[string]any{}
	}
	for _, e := range entities {
		document := map[string]any{}
		_ = json.Unmarshal(e.Spec, &document) // written by the catalog
		document["id"], document["workspace"], document["provided_by"] = e.ID, e.Workspace, e.ProvidedBy
		provided[e.Kind.Plural()] = append(provided[e.Kind.Plural()], document)
	}
	reply(w, http.StatusOK, provided)
	return nil
}

func (s *server) getEntity(w http.ResponseWriter, r *http.Request) error {
	kind, err := collection(r)
	if err != nil {
		return err
	}
	entity, err := s.Store.Get(r.Context(), r.PathValue("workspace"), kind, r.PathValue("name"))
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, render(entity))
	return nil
}

func (s *server) normalize(ctx context.Context, kind config.Kind, content []byte) (string, json.RawMessage, error) {
	catalog, err := s.Store.Catalog(ctx)
	if err != nil {
		return "", nil, err
	}
	return catalog.Normalize(kind, content)
}

func (s *server) createEntity(w http.ResponseWriter, r *http.Request) error {
	kind, err := s.writable(r)
	if err != nil {
		return err
	}
	content, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	var token string
	if kind == config.KindKey {
		content, token = withGeneratedKey(content)
	}
	name, spec, err := s.normalize(r.Context(), kind, content)
	if err != nil {
		return err
	}
	if err := s.refuseManagedPlugin(r, kind, name); err != nil {
		return err
	}
	entity, err := s.Store.Create(r.Context(), config.Entity{Workspace: r.PathValue("workspace"), Kind: kind, Name: name, Spec: spec})
	if err != nil {
		return err
	}
	document := render(entity)
	if token != "" {
		w.Header().Set("Cache-Control", "no-store")
		document["key"] = token
	}
	reply(w, http.StatusCreated, document)
	return nil
}

func (s *server) putEntity(w http.ResponseWriter, r *http.Request) error {
	kind, err := s.writable(r)
	if err != nil {
		return err
	}
	content, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	name, spec, err := s.normalize(r.Context(), kind, content)
	if err != nil {
		return err
	}
	if name != r.PathValue("name") {
		return invalidField("name", "does not match the URL")
	}
	if err := s.refuseManagedPlugin(r, kind, name); err != nil {
		return err
	}
	entity, err := s.Store.Put(r.Context(), config.Entity{Workspace: r.PathValue("workspace"), Kind: kind, Name: name, Spec: spec})
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, render(entity))
	return nil
}

func (s *server) deleteEntity(w http.ResponseWriter, r *http.Request) error {
	kind, err := s.writable(r)
	if err != nil {
		return err
	}
	if err := s.refuseManagedPlugin(r, kind, r.PathValue("name")); err != nil {
		return err
	}
	if err := s.Store.Delete(r.Context(), r.PathValue("workspace"), kind, r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// withGeneratedKey adds the hash of a new key to a document that has none.
// Anything else is left to the validation.
func withGeneratedKey(content []byte) ([]byte, string) {
	var document map[string]any
	if json.Unmarshal(content, &document) != nil || document == nil {
		return content, ""
	}
	if _, provided := document["sha256"]; provided {
		return content, ""
	}
	key, hash := apikey.Generate()
	document["sha256"] = hash
	completed, _ := json.Marshal(document) // decoded from JSON just above
	return completed, key
}
