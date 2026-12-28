package app

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

const joinTimeout = 10 * time.Second

// enrol obtains the first certificate of a gateway that has a token. It tries until it works,
// and returns false when ctx ends before. The other gateways have nothing to do.
func enrol(ctx context.Context, c Config, logger *slog.Logger) bool {
	gateway := identityOf(c)
	if c.TokenFile != "" || c.JoinToken == "" && c.JoinTokenFile == "" || gateway.Member() {
		return true
	}
	joining := gateway.Join()
	backoff := c.MinBackoff
	for {
		err := join(ctx, c, joining)
		if err == nil {
			logger.Info("this gateway joined the control plane", "address", c.ControlPlane)
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		delay := rand.N(backoff) + time.Millisecond // #nosec G404 -- not a secret
		logger.Warn("this gateway cannot join the control plane", "error", err, "retry_in", delay)
		select {
		case <-ctx.Done():
			return false
		case <-time.After(delay):
		}
		backoff = min(backoff*2, c.MaxBackoff)
	}
}

// join presents the token once.
func join(ctx context.Context, c Config, joining pki.Joining) error {
	token, err := c.joinToken()
	if err != nil {
		return err
	}
	config, err := joining.TLS(token)
	if err != nil {
		return err
	}
	conn, err := grpc.NewClient(c.ControlPlane, connectionOptions(c, credentials.NewTLS(config))...)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(ctx, joinTimeout)
	defer cancel()
	answer, err := syncpb.NewConfigSyncClient(conn).Join(ctx, &syncpb.JoinRequest{Token: token, Request: joining.Request()})
	if err != nil {
		return err
	}
	return joining.Accept(token, pki.Membership{
		Certificate: answer.GetCertificate(), Authority: answer.GetAuthority(), VerifyingKeys: answer.GetVerifyingKey(),
	})
}

// joinToken reads the file each time: the control plane replaces it.
func (c Config) joinToken() (string, error) {
	if c.JoinToken != "" {
		return strings.TrimSpace(c.JoinToken), nil
	}
	content, err := os.ReadFile(c.JoinTokenFile)
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("the control plane has not written SOAIG_JOIN_TOKEN_FILE yet")
	}
	return strings.TrimSpace(string(content)), err
}
