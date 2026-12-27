package kubernetes

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"
)

// Paths of the collections that an ingress controller follows, in every namespace.
const (
	IngressesPath = "/apis/networking.k8s.io/v1/ingresses"
	ServicesPath  = "/api/v1/services"
)

// PathExact is the type of a path without anything after it. Soaig reads the others as prefixes.
const PathExact = "Exact"

// Meta is what Soaig reads of the metadata of an object.
type Meta struct {
	Namespace         string            `json:"namespace"`
	Name              string            `json:"name"`
	UID               string            `json:"uid"`
	ResourceVersion   string            `json:"resourceVersion"`
	Generation        int64             `json:"generation"`
	CreationTimestamp time.Time         `json:"creationTimestamp"`
	Labels            map[string]string `json:"labels"`
	Annotations       map[string]string `json:"annotations"`
}

// Key is "namespace/name".
func (m Meta) Key() string { return m.Namespace + "/" + m.Name }

// Metadata returns the receiver, for the types that embed it.
func (m Meta) Metadata() Meta { return m }

// Ingress is an object of networking.k8s.io/v1.
type Ingress struct {
	Meta `json:"metadata"`
	Spec struct {
		IngressClassName string          `json:"ingressClassName"`
		DefaultBackend   *IngressBackend `json:"defaultBackend"`
		TLS              []struct {
			SecretName string `json:"secretName"`
		} `json:"tls"`
		Rules []IngressRule `json:"rules"`
	} `json:"spec"`
	Status struct {
		LoadBalancer LoadBalancer `json:"loadBalancer"`
	} `json:"status"`
}

// IngressRule leads the paths of a host.
type IngressRule struct {
	Host string `json:"host"`
	HTTP struct {
		Paths []struct {
			Path     string         `json:"path"`
			PathType string         `json:"pathType"`
			Backend  IngressBackend `json:"backend"`
		} `json:"paths"`
	} `json:"http"`
}

// IngressBackend names a port of a service, with its name or its number.
type IngressBackend struct {
	Service *struct {
		Name string `json:"name"`
		Port struct {
			Name   string `json:"name"`
			Number int    `json:"number"`
		} `json:"port"`
	} `json:"service"`
}

// LoadBalancer tells where the traffic must go.
type LoadBalancer struct {
	Ingress []Address `json:"ingress"`
}

// Address is an address or a name of a load balancer.
type Address struct {
	IP       string `json:"ip,omitempty"`
	Hostname string `json:"hostname,omitempty"`
}

// Service is an object of the core API.
type Service struct {
	Meta `json:"metadata"`
	Spec struct {
		Type      string        `json:"type"`
		ClusterIP string        `json:"clusterIP"`
		Ports     []ServicePort `json:"ports"`
	} `json:"spec"`
	Status struct {
		LoadBalancer LoadBalancer `json:"loadBalancer"`
	} `json:"status"`
}

// ServicePort is a port of a service.
type ServicePort struct {
	Name        string `json:"name"`
	Port        int    `json:"port"`
	AppProtocol string `json:"appProtocol"`
	// TargetPort is the one of the pods, a number or a name.
	TargetPort any `json:"targetPort"`
}

// SecretIn returns the files of a secret of any namespace, nil if there is none.
func (c *Client) SecretIn(ctx context.Context, namespace, name string) (map[string][]byte, error) {
	var found secret
	err := c.call(ctx, http.MethodGet, namespaced("/api/v1", namespace, "secrets", name), nil, &found)
	if hasCode(err, http.StatusNotFound) {
		return nil, nil
	}
	return found.Data, err
}

// PublishIngress writes where the traffic of an Ingress must go.
func (c *Client) PublishIngress(ctx context.Context, ingress Meta, addresses []Address) error {
	path := namespaced("/apis/networking.k8s.io/v1", ingress.Namespace, "ingresses", ingress.Name)
	return c.call(ctx, http.MethodPatch, path+"/status?force=true&fieldManager="+fieldManager, map[string]any{
		"apiVersion": "networking.k8s.io/v1", "kind": "Ingress",
		"metadata": metadata{Name: ingress.Name},
		"status":   map[string]any{"loadBalancer": LoadBalancer{Ingress: addresses}},
	}, &struct{}{})
}

// WarnIngress adds an event to an Ingress, that "kubectl describe" shows.
func (c *Client) WarnIngress(ctx context.Context, ingress Meta, reason, message string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	return c.call(ctx, http.MethodPost, namespaced("/api/v1", ingress.Namespace, "events", ""), map[string]any{
		"apiVersion": "v1", "kind": "Event", "type": "Warning", "reason": reason, "message": message,
		"metadata": map[string]string{"generateName": "soaig-", "namespace": ingress.Namespace},
		"involvedObject": map[string]string{
			"apiVersion": "networking.k8s.io/v1", "kind": "Ingress",
			"namespace": ingress.Namespace, "name": ingress.Name, "uid": ingress.UID,
		},
		"source": map[string]string{"component": "soaig-ingress"}, "count": 1, "firstTimestamp": now, "lastTimestamp": now,
	}, &struct{}{})
}

func namespaced(api, namespace, kind, name string) string {
	path := api + "/namespaces/" + url.PathEscape(namespace) + "/" + kind
	if name != "" {
		path += "/" + url.PathEscape(name)
	}
	return path
}

// IsMissing tells whether the cluster does not have what it was asked for.
func IsMissing(err error) bool { return hasCode(err, http.StatusNotFound) }

// IsConflict tells whether an object changed since it was read.
func IsConflict(err error) bool { return hasCode(err, http.StatusConflict) }

func hasCode(err error, code int) bool {
	var status *StatusError
	return errors.As(err, &status) && status.Code == code
}
