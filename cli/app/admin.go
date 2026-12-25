package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/soaig-org/soaig-core/internal/config"
)

const requestTimeout = 60 * time.Second

// call is one request to the Admin API.
type call struct {
	method, path string
	// contentType is empty without a body.
	contentType string
	body        []byte
}

// callAdmin returns the answer, or the error that the Admin API gives.
func callAdmin(ctx context.Context, env Env, c call) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	request, err := newAdminRequest(ctx, env, c)
	if err != nil {
		return nil, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	if response.StatusCode >= http.StatusMultipleChoices {
		return nil, failure(response.Status, content)
	}
	return content, nil
}

func newAdminRequest(ctx context.Context, env Env, c call) (*http.Request, error) {
	base := env.Getenv("SOAIG_ADMIN_URL")
	if base == "" {
		base = "http://localhost:8001"
	}
	token := env.Getenv("SOAIG_ADMIN_TOKEN")
	if token == "" {
		return nil, errors.New("SOAIG_ADMIN_TOKEN is not set")
	}
	request, err := http.NewRequestWithContext(ctx, c.method, strings.TrimSuffix(base, "/")+c.path, bytes.NewReader(c.body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if c.contentType != "" {
		request.Header.Set("Content-Type", c.contentType)
	}
	return request, nil
}

// failure turns an error answer of the Admin API into an error.
func failure(status string, content []byte) error {
	var body struct {
		Error struct {
			Message  string           `json:"message"`
			Problems []config.Problem `json:"problems"`
		} `json:"error"`
	}
	if json.Unmarshal(content, &body) != nil || body.Error.Message == "" {
		return fmt.Errorf("the control plane answered %s", status)
	}
	if len(body.Error.Problems) > 0 {
		return fmt.Errorf("%s\n%w", body.Error.Message, &config.ValidationError{Problems: body.Error.Problems})
	}
	return errors.New(body.Error.Message)
}
