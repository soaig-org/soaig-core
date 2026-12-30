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
	"github.com/soaig-org/soaig-core/internal/testjq"
)

func TestMain(m *testing.M) { testjq.Main(m) }

// install returns a program that runs a script, and what this script receives.
func install(t *testing.T, script string) (program *jq.Program, received func() string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("only a Linux runs the program of a package")
	}
	file := filepath.Join(t.TempDir(), "received")
	program, err := jq.New(testjq.Program(t, fmt.Sprintf("/bin/cat >> %s\n%s\n", file, script)))
	if err != nil {
		t.Fatal(err)
	}
	return program, func() string {
		content, _ := os.ReadFile(file)
		return string(content)
	}
}

func TestTry(t *testing.T) {
	input := "1"
	t.Setenv("SECRET", "hidden")
	program, received := install(t, `echo "{\"output\":\"2$SECRET\"}"`)
	outcome, err := program.Try(t.Context(), jq.Trial{Filter: ".+1", Input: &input})
	if err != nil || outcome.Output == nil || *outcome.Output != "2" {
		t.Errorf("%+v, %v", outcome, err)
	}
	if received() != `{"filter":".+1","input":"1"}` {
		t.Errorf("received %s", received())
	}

	program, _ = install(t, "exit 3")
	outcome, err = program.Try(t.Context(), jq.Trial{})
	if err != nil || outcome.Error == nil || !strings.Contains(outcome.Error.Error(), "too long") {
		t.Errorf("%+v, %v", outcome, err)
	}

	program, _ = install(t, "echo hello")
	if _, err = program.Try(t.Context(), jq.Trial{}); err == nil {
		t.Error("an answer that is not JSON is accepted")
	}
}

func TestTryStops(t *testing.T) {
	program, _ := install(t, "")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 20 { // The turn is free, so either way may be taken.
		if _, err := program.Try(ctx, jq.Trial{}); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	program, err := jq.New([]byte("not a program"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := program.Try(t.Context(), jq.Trial{}); err == nil {
		t.Error("a file that does not run is accepted")
	}
	if err := program.Validate("not checked"); err == nil {
		t.Error("a filter that could not be checked is accepted")
	}
}

func TestWithoutProgram(t *testing.T) {
	program, err := jq.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := program.Try(t.Context(), jq.Trial{}); !errors.Is(err, jq.ErrMissing) {
		t.Error(err)
	}
	if err := program.Validate(".a |"); err != nil {
		t.Error(err)
	}
}

func TestValidate(t *testing.T) {
	program, received := install(t, "echo '{}'")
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

	program, _ = install(t, `echo '{"error":{"source":"filter","message":"expected term","line":2,"column":5}}'`)
	if err := program.Validate(".a |"); err == nil || err.Error() != "line 2, column 5: expected term" {
		t.Error(err)
	}
}

func TestExamplesDoNotDelayValidate(t *testing.T) {
	slow, received := install(t, "exec /bin/sleep 30")
	quick, _ := install(t, "echo '{}'")
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_, _ = slow.Try(ctx, jq.Trial{Filter: "slow"})
	}()
	for received() == "" {
		time.Sleep(time.Millisecond)
	}
	if err := quick.Validate(".quick"); err != nil {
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
	program, received := install(t, "echo '{}'")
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
