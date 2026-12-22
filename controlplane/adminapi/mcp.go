package adminapi

import (
	"io"
	"net/http"

	"github.com/soaig-org/soaig-core/internal/openapi"
)

// convertOpenAPI only proposes tools: nothing is stored.
func (s *server) convertOpenAPI(w http.ResponseWriter, r *http.Request) error {
	content, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	result, err := openapi.Convert(content)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, result)
	return nil
}
