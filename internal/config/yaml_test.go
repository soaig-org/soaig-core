package config_test

import (
	"reflect"
	"testing"

	"github.com/soaig-org/soaig-core/internal/config"
)

func TestDecodeYAML(t *testing.T) {
	var got any
	err := config.DecodeYAML([]byte(`
version: &version 2023-06-01
list: [2023-06-01T10:00:00Z, *version, 12, true, null]
2024-01-01: key
`), &got)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"version": "2023-06-01", "list": []any{"2023-06-01T10:00:00Z", "2023-06-01", 12, true, nil}, "2024-01-01": "key",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %#v\nwant %#v", got, want)
	}
	for _, content := range []string{"a: [", "{a: 1, a: 2}"} {
		if config.DecodeYAML([]byte(content), &got) == nil {
			t.Errorf("%q is accepted", content)
		}
	}
}
