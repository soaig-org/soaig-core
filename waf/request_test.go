package waf_test

import (
	"reflect"
	"testing"

	"github.com/soaig-org/soaig-core/waf"
)

func TestParseRequest(t *testing.T) {
	got, err := waf.ParseRequest([]byte("POST /a b?c=d HTTP/1.1\nhost: a.test\nx: y: z\nempty: \n\nbody\n\nend"))
	want := &waf.Request{
		Method: "POST", Target: "/a b?c=d", Protocol: "HTTP/1.1",
		Headers: []waf.Header{{Name: "host", Value: "a.test"}, {Name: "x", Value: "y: z"}, {Name: "empty"}},
		Body:    []byte("body\n\nend"),
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
	for _, text := range []string{"", "GET / HTTP/1.1\nhost: a.test\n", "GET /\n\n", "\n\n"} {
		if _, err := waf.ParseRequest([]byte(text)); err == nil {
			t.Errorf("%q is not a request", text)
		}
	}
}
