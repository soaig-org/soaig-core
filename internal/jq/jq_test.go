package jq_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/internal/jq"
)

// install puts a script in the place of the program. It keeps what it receives.
func install(t *testing.T, script string) (received func() string) {
	t.Helper()
	directory := t.TempDir()
	file := filepath.Join(directory, "received")
	content := fmt.Sprintf("#!/bin/sh\n/bin/cat >> %s\n%s\n", file, script)
	if err := os.WriteFile(filepath.Join(directory, "soaig-mapper"), []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory)
	return func() string {
		content, _ := os.ReadFile(file)
		return string(content)
	}
}

func TestTry(t *testing.T) {
	input := "1"
	t.Setenv("SECRET", "hidden")
	received := install(t, `echo "{\"output\":\"2$SECRET\"}"`)
	outcome, err := jq.Try(t.Context(), jq.Trial{Filter: ".+1", Input: &input})
	if err != nil || outcome.Output == nil || *outcome.Output != "2" {
		t.Errorf("%+v, %v", outcome, err)
	}
	if received() != `{"filter":".+1","input":"1"}` {
		t.Errorf("received %s", received())
	}

	install(t, "exit 3")
	outcome, err = jq.Try(t.Context(), jq.Trial{})
	if err != nil || outcome.Error == nil || !strings.Contains(outcome.Error.Error(), "too long") {
		t.Errorf("%+v, %v", outcome, err)
	}

	install(t, "echo hello")
	if _, err = jq.Try(t.Context(), jq.Trial{}); err == nil {
		t.Error("an answer that is not JSON is accepted")
	}
}

func TestTryStops(t *testing.T) {
	install(t, "")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 20 { // The turn is free, so either way may be taken.
		if _, err := jq.Try(ctx, jq.Trial{}); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "soaig-mapper")
	if err := os.WriteFile(file, []byte("not a program"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(file))
	if _, err := jq.Try(t.Context(), jq.Trial{}); err == nil {
		t.Error("a file that does not run is accepted")
	}
	if err := jq.Validate("not checked"); err == nil {
		t.Error("a filter that could not be checked is accepted")
	}
	t.Setenv("PATH", "")
	if _, err := jq.Try(t.Context(), jq.Trial{}); !errors.Is(err, jq.ErrMissing) {
		t.Error(err)
	}
}

func TestValidate(t *testing.T) {
	received := install(t, "echo '{}'")
	for range 2 {
		if err := jq.Validate(".once"); err != nil {
			t.Error(err)
		}
	}
	if received() != `{"filter":".once"}` {
		t.Errorf("received %s", received())
	}
	if err := jq.Validate(1); err != nil {
		t.Error(err)
	}

	install(t, `echo '{"error":{"source":"filter","message":"expected term","line":2,"column":5}}'`)
	if err := jq.Validate(".a |"); err == nil || err.Error() != "line 2, column 5: expected term" {
		t.Error(err)
	}
	// It is still known, although this program refuses everything.
	if err := jq.Validate(".once"); err != nil {
		t.Error(err)
	}

	t.Setenv("PATH", "")
	if err := jq.Validate(".a |"); err != nil {
		t.Error(err)
	}
}

func TestExamplesDoNotDelayValidate(t *testing.T) {
	received := install(t, "exec /bin/sleep 30")
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, _ = jq.Try(ctx, jq.Trial{Filter: "slow"})
	}()
	for received() == "" {
		time.Sleep(time.Millisecond)
	}
	install(t, "echo '{}'")
	if err := jq.Validate(".quick"); err != nil {
		t.Error(err)
	}
	select {
	case <-ended:
		t.Error("the filter waited for the example")
	default:
	}
	cancel()
	<-ended
}

func TestValidateForgets(t *testing.T) {
	received := install(t, "echo '{}'")
	for i := range 1001 {
		if err := jq.Validate(fmt.Sprint("forget", i)); err != nil {
			t.Fatal(err)
		}
	}
	before := len(received())
	if err := jq.Validate("forget0"); err != nil || len(received()) == before {
		t.Error("the first filter is still known")
	}
}
