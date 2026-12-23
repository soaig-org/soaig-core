package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
)

type result = map[string]any

func (s *Server) answer(ctx context.Context, method string, p params) (result, error) {
	switch method {
	case "initialize":
		return s.initialize(p), nil
	case "server/discover":
		return cacheable(result{
			"supportedVersions": versions(), "capabilities": s.capabilities(), "instructions": s.Instructions,
		}), nil
	case "ping":
		return result{}, nil
	case "tools/list":
		return cacheable(result{"tools": s.definitions()}), nil
	case "tools/call":
		return s.call(ctx, p)
	case "events/list":
		return result{"events": s.eventTypes()}, nil
	case "events/poll":
		return s.poll(ctx, p)
	default:
		return nil, refuse(http.StatusOK, methodNotFound, "Method not found")
	}
}

func (s *Server) info() result { return result{"name": s.Name, "version": s.Version} }

func (s *Server) initialize(p params) result {
	version := legacy
	if p.ProtocolVersion == oldest {
		version = oldest
	}
	return result{
		"protocolVersion": version, "capabilities": s.capabilities(), "serverInfo": s.info(), "instructions": s.Instructions,
	}
}

func (s *Server) capabilities() result {
	return result{"tools": result{}, "extensions": result{eventsExtension: result{}}}
}

func cacheable(r result) result {
	r["ttlMs"], r["cacheScope"] = listTTLMilliseconds, "private"
	return r
}

func (s *Server) definitions() []result {
	list := []result{}
	for _, tool := range s.Tools {
		list = append(list, result{
			"name": tool.Name, "description": tool.Description, "inputSchema": tool.InputSchema,
			"annotations": result{"readOnlyHint": true, "openWorldHint": false},
		})
	}
	return list
}

func (s *Server) call(ctx context.Context, p params) (result, error) {
	i := slices.IndexFunc(s.Tools, func(tool Tool) bool { return tool.Name == p.Name })
	if i < 0 {
		return nil, refuse(http.StatusOK, invalidParams, "Unknown tool: "+p.Name)
	}
	value, err := s.Tools[i].Call(ctx, p.Arguments)
	var refusal Refusal
	if errors.As(err, &refusal) {
		return result{"content": text(refusal.Error()), "isError": true}, nil
	}
	if err != nil {
		return nil, err
	}
	content, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	// The clients that do not read the structured content show the text to the model.
	return result{"content": text(string(content)), "structuredContent": json.RawMessage(content), "isError": false}, nil
}

func text(value string) []result { return []result{{"type": "text", "text": value}} }
