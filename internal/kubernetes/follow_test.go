package kubernetes_test

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/kubernetes"
	"github.com/soaig-org/soaig-core/internal/testkube"
)

func item(name string) string { return fmt.Sprintf(`{"metadata":{"namespace":"n","name":%q}}`, name) }

func TestFollow(t *testing.T) {
	for name, test := range map[string]struct{ page, changes, want, failure string }{
		"changes": {
			changes: `{"type":"ADDED","object":` + item("c") + `}{"type":"DELETED","object":` + item("a") + `}`,
			want:    "[a b] [a b c] [b c]",
		},
		"too old":          {changes: `{"type":"ERROR","object":{"message":"too old"}}`, want: "[a b]", failure: "too old"},
		"cut":              {changes: `{"type":`, want: "[a b]", failure: "unexpected EOF"},
		"unknown object":   {changes: `{"type":"ADDED","object":[]}`, want: "[a b]", failure: "cannot unmarshal"},
		"unreadable pages": {page: "<html>", failure: "invalid character"},
	} {
		api := testkube.New(t)
		api.Handle("GET", kubernetes.ServicesPath, func(w http.ResponseWriter, r *http.Request) {
			switch query := r.URL.Query(); {
			case query.Get("watch") != "" && query.Get("resourceVersion") == "7":
				_, _ = io.WriteString(w, test.changes)
			case test.page != "":
				_, _ = io.WriteString(w, test.page)
			case query.Get("continue") == "":
				_, _ = io.WriteString(w, `{"metadata":{"continue":"more"},"items":[`+item("a")+`]}`)
			default:
				_, _ = io.WriteString(w, `{"metadata":{"resourceVersion":"7"},"items":[`+item("b")+`]}`)
			}
		})
		var seen []string
		err := kubernetes.Follow(t.Context(), client(t, api), kubernetes.ServicesPath, func(services []kubernetes.Service) {
			var names []string
			for _, service := range services {
				names = append(names, service.Name)
			}
			slices.Sort(names)
			seen = append(seen, fmt.Sprint(names))
		})
		if got := strings.Join(seen, " "); got != test.want {
			t.Errorf("%s: got %s", name, got)
		}
		if (err == nil) != (test.failure == "") || err != nil && !strings.Contains(err.Error(), test.failure) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestFollowNeedsTheRightToWatch(t *testing.T) {
	api := testkube.New(t)
	api.Handle("GET", kubernetes.ServicesPath, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("watch") != "" {
			http.Error(w, `{"message":"no watch"}`, http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	})
	err := kubernetes.Follow(t.Context(), client(t, api), kubernetes.ServicesPath, func([]kubernetes.Service) {})
	if err == nil || !strings.Contains(err.Error(), "403: no watch") {
		t.Errorf("got %v", err)
	}
}

func TestIngressObjects(t *testing.T) {
	api := testkube.New(t)
	c, ctx := client(t, api), t.Context()
	bodies := map[string]string{}
	keep := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies[r.Method] = string(body)
		_, _ = io.WriteString(w, "{}")
	}
	api.Handle("PATCH", "/apis/networking.k8s.io/v1/namespaces/shop/ingresses/main/status", keep)
	api.Handle("POST", "/api/v1/namespaces/shop/events", keep)
	ingress := kubernetes.Meta{Namespace: "shop", Name: "main", UID: "u"}
	if err := c.PublishIngress(ctx, ingress, []kubernetes.Address{{IP: "192.0.2.1"}, {Hostname: "lb.test"}}); err != nil {
		t.Fatal(err)
	}
	if err := c.WarnIngress(ctx, ingress, "Why", "Because."); err != nil {
		t.Fatal(err)
	}
	if got := bodies["PATCH"]; !strings.Contains(got, `"status":{"loadBalancer":{"ingress":[{"ip":"192.0.2.1"},{"hostname":"lb.test"}]}}`) {
		t.Errorf("got %s", got)
	}
	if got := bodies["POST"]; !strings.Contains(got, `"message":"Because."`) || !strings.Contains(got, `"uid":"u"`) {
		t.Errorf("got %s", got)
	}

	if err := os.Remove(filepath.Join(api.AccountDir, "token")); err != nil {
		t.Fatal(err)
	}
	if err := c.WarnIngress(ctx, ingress, "Why", "Because."); err == nil {
		t.Error("no token, and no error")
	}
}
