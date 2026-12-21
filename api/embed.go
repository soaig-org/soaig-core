// Package api embeds the public contracts of Soaig: the OpenAPI description of
// the Admin API and the JSON Schemas of its entities.
package api

import "embed"

// OpenAPI describes the Admin API.
//
//go:embed openapi.yaml
var OpenAPI []byte

// Schemas holds one JSON Schema per kind of entity, in schemas/.
//
//go:embed schemas/*.json
var Schemas embed.FS
