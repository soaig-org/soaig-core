package app

import (
	"net"
	"net/http"
	"testing"
	"time"
)

// An address that takes connections and says nothing, as the one of a control plane that is
// gone, must not hold the controller for as long as a slow answer.
func TestAdminClientGivesUpSoon(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.Close() }()
	client, err := adminClient("", 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+silent.Addr().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	response, err := client.Do(request)
	if err == nil {
		_ = response.Body.Close()
		t.Error("it answered")
	}
	if waited := time.Since(start); waited > 5*time.Second {
		t.Errorf("gave up after %s", waited)
	}
}
