package config

import "slices"

// gRPC tells whether the gateway calls the service with gRPC.
func (s ServiceSpec) gRPC() bool { return s.Protocol == "grpc" || s.Protocol == "grpcs" }

// checkCallee refuses the settings that would have no effect on a gRPC service.
func (c *compiler) checkCallee(e Entity, spec ServiceSpec) {
	if spec.Path != "/" {
		c.fail(e, "path", "a gRPC service has no path: the calls name their method")
	}
	if spec.MaxBodySize != 0 {
		c.fail(e, "max_body_size", "a gRPC call is a stream: its server limits the size of the messages")
	}
}

// checkCalls refuses the plugins that would not see what they must check: a call is
// a stream of binary messages, without a body that they could read.
func (c *compiler) checkCalls(s *Snapshot) {
	callees := map[string]bool{}
	for _, service := range s.Services {
		callees[service.ID] = service.gRPC()
	}
	for _, route := range s.Routes {
		if !callees[route.Service] {
			continue
		}
		for _, p := range route.Plugins {
			if !slices.Contains(c.catalog.plugins[p.Plugin].manifest.Protocols, "grpc") {
				c.fail(Entity{Kind: KindRoute, Name: route.Name}, "service",
					"plugin %s does not work with gRPC: limit it to the services that use HTTP", p.Plugin)
			}
		}
	}
}
