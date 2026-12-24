package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"
)

const (
	maxEvents = 100
	// How often a client should ask again.
	pollMilliseconds = 10_000
)

// EventType is something that an agent may be told about. Clients ask for the new events
// again and again: the server keeps nothing for them.
type EventType struct {
	Name, Description string
	// InputSchema is the JSON Schema of the filters, PayloadSchema the one of the events.
	InputSchema, PayloadSchema json.RawMessage
	// Poll returns the events that follow a cursor. A Refusal means wrong filters or a
	// wrong cursor.
	Poll func(context.Context, Poll) (Batch, error)
}

// Poll is a question about the new events.
type Poll struct {
	Arguments json.RawMessage
	// Cursor is empty for a client that starts now.
	Cursor string
	// MaxAge is zero without limit.
	MaxAge time.Duration
	Limit  int
}

// Batch answers a poll.
type Batch struct {
	Events []Event
	// Cursor is where the next poll starts.
	Cursor string
	// Truncated tells that events after the cursor are lost.
	Truncated bool
	HasMore   bool
}

// Event is something that happened.
type Event struct {
	ID        string    `json:"eventId"`
	Name      string    `json:"name"`
	Timestamp time.Time `json:"timestamp"`
	Data      any       `json:"data"`
}

type pollParams struct {
	Cursor    *string `json:"cursor"`
	MaxAgeMs  int64   `json:"maxAgeMs"`
	MaxEvents int     `json:"maxEvents"`
}

func (s *Server) eventTypes() []result {
	list := []result{}
	for _, event := range s.Events {
		list = append(list, result{
			"name": event.Name, "description": event.Description, "delivery": []string{"poll"},
			"inputSchema": event.InputSchema, "payloadSchema": event.PayloadSchema,
		})
	}
	return list
}

func (s *Server) poll(ctx context.Context, p params) (result, error) {
	i := slices.IndexFunc(s.Events, func(event EventType) bool { return event.Name == p.Name })
	if i < 0 {
		err := refuse(http.StatusOK, notFound, "Unknown event: "+p.Name)
		err.Data = result{"kind": "event"}
		return nil, err
	}
	if p.MaxAgeMs < 0 || p.MaxEvents < 0 {
		return nil, refuse(http.StatusOK, invalidParams, "maxAgeMs and maxEvents cannot be negative.")
	}
	question := Poll{Arguments: p.Arguments, MaxAge: time.Duration(p.MaxAgeMs) * time.Millisecond, Limit: maxEvents}
	if p.Cursor != nil {
		question.Cursor = *p.Cursor
	}
	if p.MaxEvents > 0 {
		question.Limit = min(p.MaxEvents, maxEvents)
	}
	batch, err := s.Events[i].Poll(ctx, question)
	var refusal Refusal
	if errors.As(err, &refusal) {
		return nil, refuse(http.StatusOK, invalidParams, refusal.Error())
	}
	if err != nil {
		return nil, err
	}
	return result{
		"events": append([]Event{}, batch.Events...), "cursor": batch.Cursor, "truncated": batch.Truncated,
		"hasMore": batch.HasMore, "nextPollMs": pollMilliseconds,
	}, nil
}
