package app

import (
	"context"
	"fmt"
	"os"
	"strings"
)

// podToken identifies the agent by the token that Kubernetes gives to its pod.
// Kubernetes renews the file: it is read at each connection.
type podToken string

func (file podToken) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	token, err := os.ReadFile(string(file))
	if err != nil {
		return nil, fmt.Errorf("reading the token of the pod: %w", err)
	}
	return map[string]string{"authorization": "Bearer " + strings.TrimSpace(string(token))}, nil
}

func (podToken) RequireTransportSecurity() bool { return true }
