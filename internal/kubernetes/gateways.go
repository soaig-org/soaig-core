package kubernetes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// GatewayGroup is the group of the Gateway API.
const GatewayGroup = "gateway.networking.k8s.io"

const gatewayAPI = "/apis/" + GatewayGroup + "/v1"

// Paths of the collections of the Gateway API, in every namespace.
const (
	GatewayClassesPath = gatewayAPI + "/gatewayclasses"
	GatewaysPath       = gatewayAPI + "/gateways"
	HTTPRoutesPath     = gatewayAPI + "/httproutes"
	// ReferenceGrantsPath has the version that every release of the Gateway API serves.
	ReferenceGrantsPath = "/apis/" + GatewayGroup + "/v1beta1/referencegrants"
	NamespacesPath      = "/api/v1/namespaces"
)

// Condition is one of the facts of a status.
type Condition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason"`
	Message            string `json:"message"`
	ObservedGeneration int64  `json:"observedGeneration"`
	LastTransitionTime string `json:"lastTransitionTime"`
}

// Namespace groups objects.
type Namespace struct {
	Meta `json:"metadata"`
}

// GatewayClass names the controller of some gateways.
type GatewayClass struct {
	Meta `json:"metadata"`
	Spec struct {
		ControllerName string          `json:"controllerName"`
		ParametersRef  json.RawMessage `json:"parametersRef"`
	} `json:"spec"`
	Status GatewayClassStatus `json:"status"`
}

// GatewayClassStatus tells what the controller of a class can do.
type GatewayClassStatus struct {
	Conditions        []Condition `json:"conditions"`
	SupportedFeatures []Feature   `json:"supportedFeatures"`
}

// Feature is a part of the Gateway API.
type Feature struct {
	Name string `json:"name"`
}

// Gateway asks for listeners.
type Gateway struct {
	Meta `json:"metadata"`
	Spec struct {
		GatewayClassName string     `json:"gatewayClassName"`
		Listeners        []Listener `json:"listeners"`
		// What Soaig does not support is only there to be refused.
		Addresses      []json.RawMessage `json:"addresses"`
		TLS            json.RawMessage   `json:"tls"`
		Infrastructure struct {
			ParametersRef json.RawMessage `json:"parametersRef"`
		} `json:"infrastructure"`
	} `json:"spec"`
	Status GatewayStatus `json:"status"`
}

// Listener is a port of a Gateway, for a host.
type Listener struct {
	Name     string `json:"name"`
	Hostname string `json:"hostname"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	TLS      struct {
		Mode            string      `json:"mode"`
		CertificateRefs []Reference `json:"certificateRefs"`
	} `json:"tls"`
	AllowedRoutes struct {
		Kinds      []RouteKind `json:"kinds"`
		Namespaces struct {
			From     string        `json:"from"`
			Selector LabelSelector `json:"selector"`
		} `json:"namespaces"`
	} `json:"allowedRoutes"`
}

// RouteKind is a kind of object that a listener serves.
type RouteKind struct {
	Group *string `json:"group,omitempty"`
	Kind  string  `json:"kind"`
}

// GatewayStatus is what the controller says of a Gateway.
type GatewayStatus struct {
	Addresses  []GatewayAddress `json:"addresses"`
	Conditions []Condition      `json:"conditions"`
	Listeners  []ListenerStatus `json:"listeners"`
}

// GatewayAddress is where the clients of a Gateway call.
type GatewayAddress struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// ListenerStatus is what the controller says of a listener.
type ListenerStatus struct {
	Name           string      `json:"name"`
	SupportedKinds []RouteKind `json:"supportedKinds"`
	AttachedRoutes int         `json:"attachedRoutes"`
	Conditions     []Condition `json:"conditions"`
}

// Reference names an object, that can be in another namespace.
type Reference struct {
	Group     *string `json:"group,omitempty"`
	Kind      *string `json:"kind,omitempty"`
	Namespace *string `json:"namespace,omitempty"`
	Name      string  `json:"name"`
}

// ParentReference is the Gateway that a route asks for, or one of its listeners.
type ParentReference struct {
	Reference
	SectionName *string `json:"sectionName,omitempty"`
	Port        *int    `json:"port,omitempty"`
}

// HTTPRoute leads HTTP requests to services.
type HTTPRoute struct {
	Meta `json:"metadata"`
	Spec struct {
		ParentRefs []ParentReference `json:"parentRefs"`
		Hostnames  []string          `json:"hostnames"`
		Rules      []HTTPRouteRule   `json:"rules"`
	} `json:"spec"`
	Status HTTPRouteStatus `json:"status"`
}

// HTTPRouteRule leads the requests that match to its backends.
type HTTPRouteRule struct {
	Matches     []HTTPRouteMatch   `json:"matches"`
	Filters     []HTTPRouteFilter  `json:"filters"`
	BackendRefs []BackendReference `json:"backendRefs"`
	// What Soaig does not support is only there to be refused.
	Timeouts           json.RawMessage `json:"timeouts"`
	Retry              json.RawMessage `json:"retry"`
	SessionPersistence json.RawMessage `json:"sessionPersistence"`
}

// HTTPRouteMatch holds conditions that a request must meet together.
type HTTPRouteMatch struct {
	Path *struct {
		Type  string `json:"type"`
		Value string `json:"value"`
	} `json:"path"`
	Method  string `json:"method"`
	Headers []struct {
		Type  string `json:"type"`
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"headers"`
	QueryParams []json.RawMessage `json:"queryParams"`
}

// HTTPRouteFilter changes a request or answers it.
type HTTPRouteFilter struct {
	Type                  string `json:"type"`
	RequestHeaderModifier struct {
		Set    []HTTPHeader `json:"set"`
		Add    []HTTPHeader `json:"add"`
		Remove []string     `json:"remove"`
	} `json:"requestHeaderModifier"`
	RequestRedirect struct {
		Scheme     string          `json:"scheme"`
		Hostname   string          `json:"hostname"`
		Port       int             `json:"port"`
		StatusCode int             `json:"statusCode"`
		Path       json.RawMessage `json:"path"`
	} `json:"requestRedirect"`
}

// HTTPHeader is a header with its value.
type HTTPHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// BackendReference is a port of a service, with its share of the requests.
type BackendReference struct {
	Reference
	Port    int               `json:"port"`
	Weight  *int              `json:"weight"`
	Filters []json.RawMessage `json:"filters"`
}

// HTTPRouteStatus holds what each controller says of a route.
type HTTPRouteStatus struct {
	Parents []RouteParentStatus `json:"parents"`
}

// RouteParentStatus tells whether a Gateway serves a route.
type RouteParentStatus struct {
	ParentRef      ParentReference `json:"parentRef"`
	ControllerName string          `json:"controllerName"`
	Conditions     []Condition     `json:"conditions"`
}

// ReferenceGrant lets objects of other namespaces name the ones of its own.
type ReferenceGrant struct {
	Meta `json:"metadata"`
	Spec struct {
		From []struct {
			Group     string `json:"group"`
			Kind      string `json:"kind"`
			Namespace string `json:"namespace"`
		} `json:"from"`
		To []struct {
			Group string `json:"group"`
			Kind  string `json:"kind"`
			Name  string `json:"name"`
		} `json:"to"`
	} `json:"spec"`
}

// WriteGatewayClassStatus tells whether Soaig serves a class.
func (c *Client) WriteGatewayClassStatus(ctx context.Context, class Meta, status GatewayClassStatus) error {
	return c.writeStatus(ctx, GatewayClassesPath+"/"+url.PathEscape(class.Name), "GatewayClass", class, status)
}

// WriteGatewayStatus tells what Soaig does of a Gateway.
func (c *Client) WriteGatewayStatus(ctx context.Context, gateway Meta, status GatewayStatus) error {
	return c.writeStatus(ctx, namespaced(gatewayAPI, gateway.Namespace, "gateways", gateway.Name), "Gateway", gateway, status)
}

// WriteHTTPRouteStatus tells what Soaig does of a route. The status holds what the other
// controllers say too: Kubernetes refuses it when they wrote since the route was read.
func (c *Client) WriteHTTPRouteStatus(ctx context.Context, route Meta, status HTTPRouteStatus) error {
	return c.writeStatus(ctx, namespaced(gatewayAPI, route.Namespace, "httproutes", route.Name), "HTTPRoute", route, status)
}

func (c *Client) writeStatus(ctx context.Context, path, kind string, object Meta, status any) error {
	return c.call(ctx, http.MethodPatch, path+"/status?force=true&fieldManager="+fieldManager, map[string]any{
		"apiVersion": GatewayGroup + "/v1", "kind": kind,
		"metadata": metadata{Name: object.Name, ResourceVersion: object.ResourceVersion},
		"status":   status,
	}, &struct{}{})
}
