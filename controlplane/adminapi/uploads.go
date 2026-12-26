package adminapi

import (
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/marketplace"
)

// everyWorkspace stands for all of them, as in the roles of the users.
const everyWorkspace = "*"

// uploadPlugin installs the plugin whose package is the body. Nobody signed it: it is only
// for the gateways whose operator accepts such plugins.
func (s *server) uploadPlugin(w http.ResponseWriter, r *http.Request) error {
	content, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	release, files, err := marketplace.ReadUpload(content, s.Version)
	if err != nil {
		return invalidField("package", err.Error())
	}
	query := r.URL.Query()
	upload := store.Upload{
		Name: release.Name, Version: release.Version, Files: files,
		Package:    store.PluginPackage{Platform: release.Package.Platform, SHA256: release.Package.SHA256, Signature: []byte{}, Content: content},
		Workspaces: query["workspace"], KeepWorkspaces: !query.Has("workspace"),
		DryRun: query.Get("dry_run") == "true",
	}
	if slices.Contains(upload.Workspaces, everyWorkspace) {
		upload.Workspaces = nil
	}
	saved, err := s.Store.UploadPlugin(r.Context(), upload)
	if errors.Is(err, store.ErrConflict) {
		return &apiError{http.StatusConflict, "name_taken", "Another plugin already has this name. Give yours another one."}
	}
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, describeInstalled(saved))
	return nil
}

// sharePlugin chooses the workspaces that may use an uploaded plugin.
func (s *server) sharePlugin(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		// A pointer, so that a missing list does not open the plugin to everyone.
		Workspaces *[]string `json:"workspaces"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if body.Workspaces == nil {
		return invalidField("workspaces", "a list is expected")
	}
	workspaces := *body.Workspaces
	if slices.Contains(workspaces, everyWorkspace) {
		workspaces = nil
	}
	saved, err := s.Store.ShareUploadedPlugin(r.Context(), r.PathValue("name"), workspaces)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, describeInstalled(saved))
	return nil
}
