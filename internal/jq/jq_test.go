package jq_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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

// TestMain lets the program of the tests play soaig-mapper: a program that is kept in memory
// cannot be a script.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "preview" {
		fmt.Print(`{"output":"from memory"}`)
		return
	}
	os.Exit(m.Run())
}

func ofTheImage(t *testing.T) *jq.Program {
	t.Helper()
	program, err := jq.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return program
}

func TestProgramOfAPackage(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only a Linux runs it")
	}
	file, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	program, err := jq.New(content)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "")
	for range 2 {
		outcome, err := program.Try(t.Context(), jq.Trial{Filter: "."})
		if err != nil || outcome.Output == nil || *outcome.Output != "from memory" {
			t.Fatalf("%+v, %v", outcome, err)
		}
	}
	if err := program.Validate("."); err != nil {
		t.Error(err)
	}
}

func TestTry(t *testing.T) {
	program := ofTheImage(t)
	input := "1"
	t.Setenv("SECRET", "hidden")
	received := install(t, `echo "{\"output\":\"2$SECRET\"}"`)
	outcome, err := program.Try(t.Context(), jq.Trial{Filter: ".+1", Input: &input})
	if err != nil || outcome.Output == nil || *outcome.Output != "2" {
		t.Errorf("%+v, %v", outcome, err)
	}
	if received() != `{"filter":".+1","input":"1"}` {
		t.Errorf("received %s", received())
	}

	install(t, "exit 3")
	outcome, err = program.Try(t.Context(), jq.Trial{})
	if err != nil || outcome.Error == nil || !strings.Contains(outcome.Error.Error(), "too long") {
		t.Errorf("%+v, %v", outcome, err)
	}

	install(t, "echo hello")
	if _, err = program.Try(t.Context(), jq.Trial{}); err == nil {
		t.Error("an answer that is not JSON is accepted")
	}
}

func TestTryStops(t *testing.T) {
	program := ofTheImage(t)
	install(t, "")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 20 { // The turn is free, so either way may be taken.
		if _, err := program.Try(ctx, jq.Trial{}); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "soaig-mapper")
	if err := os.WriteFile(file, []byte("not a program"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(file))
	if _, err := program.Try(t.Context(), jq.Trial{}); err == nil {
		t.Error("a file that does not run is accepted")
	}
	if err := program.Validate("not checked"); err == nil {
		t.Error("a filter that could not be checked is accepted")
	}
	t.Setenv("PATH", "")
	if _, err := program.Try(t.Context(), jq.Trial{}); !errors.Is(err, jq.ErrMissing) {
		t.Error(err)
	}
}

func TestValidate(t *testing.T) {
	program := ofTheImage(t)
	received := install(t, "echo '{}'")
	for range 2 {
		if err := program.Validate(".once"); err != nil {
			t.Error(err)
		}
	}
	if received() != `{"filter":".once"}` {
		t.Errorf("received %s", received())
	}
	if err := program.Validate(1); err != nil {
		t.Error(err)
	}

	install(t, `echo '{"error":{"source":"filter","message":"expected term","line":2,"column":5}}'`)
	if err := program.Validate(".a |"); err == nil || err.Error() != "line 2, column 5: expected term" {
		t.Error(err)
	}
	// It is still known, although this program refuses everything.
	if err := program.Validate(".once"); err != nil {
		t.Error(err)
	}

	t.Setenv("PATH", "")
	if err := program.Validate(".a |"); err != nil {
		t.Error(err)
	}
}

func TestExamplesDoNotDelayValidate(t *testing.T) {
	program := ofTheImage(t)
	received := install(t, "exec /bin/sleep 30")
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, _ = program.Try(ctx, jq.Trial{Filter: "slow"})
	}()
	for received() == "" {
		time.Sleep(time.Millisecond)
	}
	install(t, "echo '{}'")
	if err := program.Validate(".quick"); err != nil {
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
	program := ofTheImage(t)
	received := install(t, "echo '{}'")
	for i := range 1001 {
		if err := program.Validate(fmt.Sprint("forget", i)); err != nil {
			t.Fatal(err)
		}
	}
	before := len(received())
	if err := program.Validate("forget0"); err != nil || len(received()) == before {
		t.Error("the first filter is still known")
	}
}
