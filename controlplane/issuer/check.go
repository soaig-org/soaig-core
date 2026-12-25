package issuer

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// pauses is how many times to wait for the gateways: they connect again within ten seconds
// when the control plane restarts, and read the thumbprint every ten seconds.
const pauses = 5

// errUnsure means that the control plane cannot see what the authority will.
var errUnsure = errors.New("the control plane cannot reach the host, the authority may")

// unreadyError is why the authority would refuse a host for sure.
type unreadyError struct{ reason string }

func (e *unreadyError) Error() string { return e.reason }

// checkGateways asks for the proof as the authority does. An attempt that is bound to fail
// would count in the limits of the authority. When the control plane cannot reach the
// host, nothing is sure: many networks do not let a machine call their own public address.
// It then gives the gateways the time to be ready, and lets the authority look.
func (i *Issuer) checkGateways(ctx context.Context, host, thumbprint string) error {
	start := time.Now()
	for {
		err := i.checkOnce(ctx, host, thumbprint)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil || time.Since(start) >= pauses*i.CheckPause {
			if errors.Is(err, errUnsure) {
				i.Logger.Info("nothing is sure before the authority looks", "host", host, "error", err)
				return nil
			}
			return err
		}
		pause(ctx, i.CheckPause)
	}
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (i *Issuer) checkOnce(ctx context.Context, host, thumbprint string) error {
	token := rand.Text()
	address := "http://" + host + "/.well-known/acme-challenge/" + token
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return &unreadyError{fmt.Sprintf("%s is not the name of a site.", host)}
	}
	if proxy, _ := i.Proxy(request); proxy != nil {
		return errUnsure // the answer would say more about the proxy than about the host
	}
	response, err := i.HTTPClient.Do(request)
	var unknown *net.DNSError
	if errors.As(err, &unknown) && unknown.IsNotFound {
		return &unreadyError{fmt.Sprintf("The DNS does not know %s.", host)}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", errUnsure, err)
	}
	defer func() { _ = response.Body.Close() }()
	wanted := token + "." + thumbprint
	body, _ := io.ReadAll(io.LimitReader(response.Body, int64(len(wanted))+1)) // an incomplete one is wrong
	if strings.TrimSpace(string(body)) != wanted {
		return &unreadyError{fmt.Sprintf("%s does not lead to a gateway that serves this workspace in HTTPS, on the port 80. It answered %d.",
			host, response.StatusCode)}
	}
	return nil
}
