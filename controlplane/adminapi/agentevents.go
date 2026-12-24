package adminapi

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/mcp"
	"github.com/soaig-org/soaig-core/controlplane/monitoring"
	"github.com/soaig-org/soaig-core/controlplane/store"
)

const problemSchema = `{"type":"object","properties":{
	"id":{"type":"integer"},"kind":{"type":"string"},"family":{"type":"string"},
	"severity":{"type":"string","enum":["critical","warning","info"]},
	"workspace":{"type":"string"},"cluster":{"type":"string"},"object":{"type":"string"},"message":{"type":"string"},
	"first_seen_at":{"type":"string","format":"date-time"},"last_seen_at":{"type":"string","format":"date-time"},
	"closed_at":{"type":"string","format":"date-time"}}}`

const eventFilters = `{"min_severity":{"type":"string","enum":["critical","warning","info"],"default":"info"},` + workspaceField + `}`

func (s *server) problemEvents() []mcp.EventType {
	event := func(name, description string, closed bool) mcp.EventType {
		return mcp.EventType{
			Name: name, Description: description, InputSchema: objectSchema(eventFilters), PayloadSchema: json.RawMessage(problemSchema),
			Poll: func(ctx context.Context, poll mcp.Poll) (mcp.Batch, error) {
				return s.pollProblems(ctx, name, closed, poll)
			},
		}
	}
	return []mcp.EventType{
		event("problem.opened", "A problem was found and confirmed: a gateway, a service, an attack, a quota.", false),
		event("problem.closed", "A problem has ended for a few minutes.", true),
	}
}

type eventArguments struct {
	MinSeverity string `json:"min_severity"`
	Workspace   string `json:"workspace"`
}

// cursor is a place in the list of the events. The time tells how long ago the client was
// there: what ended too long before now was deleted.
type cursor struct {
	sequence int64
	at       time.Time
}

func (c cursor) String() string { return fmt.Sprintf("%d-%d", c.sequence, c.at.UnixMilli()) }

func parseCursor(text string) (cursor, error) {
	var sequence, at int64
	if _, err := fmt.Sscanf(text, "%d-%d", &sequence, &at); err != nil {
		return cursor{}, mcp.Refusal("This cursor is not valid.")
	}
	return cursor{sequence, time.UnixMilli(at)}, nil
}

func (s *server) pollProblems(ctx context.Context, name string, closed bool, poll mcp.Poll) (mcp.Batch, error) {
	arguments, err := readArguments[eventArguments](poll.Arguments)
	if err != nil {
		return mcp.Batch{}, err
	}
	wanted, err := s.wantedProblems(ctx, arguments)
	if err != nil {
		return mcp.Batch{}, refusal(err)
	}
	if poll.Cursor == "" {
		last, err := s.Store.LastProblemEvent(ctx)
		return mcp.Batch{Cursor: cursor{last, s.Now()}.String()}, err
	}
	from, err := parseCursor(poll.Cursor)
	if err != nil {
		return mcp.Batch{}, err
	}
	age := store.ProblemRetention
	if poll.MaxAge > 0 {
		age = min(age, poll.MaxAge)
	}
	oldest := s.Now().Add(-age)
	events, err := s.Store.ProblemEvents(ctx, closed, from.sequence, oldest, poll.Limit)
	if err != nil {
		return mcp.Batch{}, err
	}
	batch := mcp.Batch{Truncated: from.at.Before(oldest), HasMore: len(events) == poll.Limit}
	for _, event := range events {
		from.sequence = event.Sequence
		if wanted(event.Problem) {
			batch.Events = append(batch.Events, mcp.Event{
				ID: fmt.Sprintf("%s-%d", name, event.ID), Name: name, Timestamp: event.At.UTC(), Data: described(event.Problem),
			})
		}
	}
	from.at = s.Now()
	batch.Cursor = from.String()
	return batch, nil
}

// wantedProblems checks the filters, and joins them to the rights of the caller. A client
// asks each time: a right that was removed applies at once.
func (s *server) wantedProblems(ctx context.Context, a eventArguments) (func(store.Problem) bool, error) {
	if a.MinSeverity != "" && !monitoring.IsSeverity(a.MinSeverity) {
		return nil, mcp.Refusal("min_severity must be critical, warning or info.")
	}
	if err := s.inWorkspace(ctx, a.Workspace); err != nil {
		return nil, err
	}
	allowed, err := s.maySee(ctx)
	return func(p store.Problem) bool {
		return allowed(p) && (a.Workspace == "" || p.Workspace == a.Workspace) &&
			(a.MinSeverity == "" || monitoring.AtLeast(p.Severity, a.MinSeverity))
	}, err
}
