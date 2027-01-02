package app

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/soaig-org/soaig-core/internal/syncpb"
)

// maxLiveBytes is over what the gateway can hold, see soaig_live in nginx.conf.template.
const maxLiveBytes = 2 << 20

// live gives the gateway what people watch, and sends the requests that it captured. The
// gateway captures nothing once it stops receiving the watches.
func (a *agent) live(ctx context.Context, c *connection) {
	ticker := time.NewTicker(a.LivePeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		watches := c.watches.Load()
		if len(watches.GetBody()) == 0 {
			continue
		}
		if requests := a.gateway.live(ctx, watches.GetBody()); len(requests) > 0 {
			// A failure also ends receive, which reconnects.
			_ = c.send(&syncpb.AgentMessage{Message: &syncpb.AgentMessage_LiveRequests{LiveRequests: &syncpb.LiveRequests{Body: requests}}})
		}
	}
}

// live returns nil when the gateway has nothing, or does not answer: nobody needs these
// requests later.
func (g *gateway) live(ctx context.Context, watches []byte) []byte {
	response, err := g.send(ctx, http.MethodPost, "/live", watches)
	if err != nil {
		return nil
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil
	}
	requests, err := io.ReadAll(io.LimitReader(response.Body, maxLiveBytes))
	if err != nil {
		return nil
	}
	return requests
}
