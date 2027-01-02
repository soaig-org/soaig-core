package app_test

import (
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/internal/syncpb"
)

func (c connection) watch(t *testing.T, body string) {
	t.Helper()
	if err := c.stream.Send(&syncpb.ControlMessage{Message: &syncpb.ControlMessage_Watches{Watches: &syncpb.Watches{Body: []byte(body)}}}); err != nil {
		t.Fatal(err)
	}
}

func TestLiveRequests(t *testing.T) {
	f := setup(t)
	asked := make(chan string, 1000)
	answers := make(chan func(http.ResponseWriter), 10)
	f.gateway.live = func(w http.ResponseWriter, r *http.Request) {
		watches, _ := io.ReadAll(r.Body)
		asked <- string(watches)
		select {
		case answer := <-answers:
			answer(w)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}
	// What fails is lost, and the next ones still arrive.
	answers <- func(w http.ResponseWriter) { w.Header().Set("Content-Length", "100"); _, _ = io.WriteString(w, "cut") }
	answers <- func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadRequest) }
	answers <- func(w http.ResponseWriter) { _, _ = io.WriteString(w, `{"requests":[]}`) }
	f.startAgent(t)
	c := f.accept(t)
	c.hello(t)
	c.watch(t, `[{"id":"a"}]`)
	time.Sleep(5 * f.config.LivePeriod) // the gateway is still starting
	if len(asked) != 0 {
		t.Error("nobody can have asked")
	}
	f.startGateway(t)
	for {
		if requests := c.next(t).GetLiveRequests(); requests != nil {
			if string(requests.GetBody()) != `{"requests":[]}` {
				t.Errorf("got %s", requests.GetBody())
			}
			break
		}
	}
	if got := <-asked; got != `[{"id":"a"}]` {
		t.Errorf("got %s", got)
	}

	c.watch(t, "")
	time.Sleep(5 * f.config.LivePeriod)
	for len(asked) > 0 {
		<-asked
	}
	time.Sleep(5 * f.config.LivePeriod)
	if len(asked) != 0 {
		t.Error("the gateway still captures the requests")
	}
}
