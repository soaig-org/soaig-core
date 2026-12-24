// Package jq checks and tries the filters of the plugin data-mapper, with the program
// that runs them in the gateways.
package jq

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sync"
)

// program is in the images of the gateway and of the control plane.
const program = "soaig-mapper"

// ErrMissing means that the program is not on this machine.
var ErrMissing = errors.New(program + " is not installed")

// Trial is a filter to check, on an example when there is one.
type Trial struct {
	Filter string  `json:"filter"`
	Input  *string `json:"input,omitempty"`
}

// Outcome holds the result of a trial, or what is wrong. Without example, neither.
type Outcome struct {
	Output *string `json:"output,omitempty"`
	Error  *Error  `json:"error,omitempty"`
}

// Error tells what to correct.
type Error struct {
	// Source is "filter", "input" when the example is not JSON, or "result" when the
	// filter does not give one document.
	Source  string `json:"source"`
	Message string `json:"message"`
	// Line and Column start at 1. Only a mistake in the filter has them.
	Line   int `json:"line,omitempty"`
	Column int `json:"column,omitempty"`
}

func (e *Error) Error() string {
	if e.Line == 0 {
		return e.Message
	}
	return fmt.Sprintf("line %d, column %d: %s", e.Line, e.Column, e.Message)
}

// Each trial may take 64 MiB: one runs at a time. The configurations have their own turn,
// so that the examples of a user never delay the changes of another one.
var (
	examples = make(chan struct{}, 1)
	checks   = make(chan struct{}, 1)
)

// Try runs a filter. The program ends by itself after a second.
func Try(ctx context.Context, trial Trial) (Outcome, error) {
	return run(ctx, examples, trial)
}

func run(ctx context.Context, turn chan struct{}, trial Trial) (Outcome, error) {
	path, err := exec.LookPath(program)
	if err != nil {
		return Outcome{}, ErrMissing
	}
	request, err := json.Marshal(trial)
	if err != nil {
		return Outcome{}, err
	}
	select {
	case turn <- struct{}{}:
		defer func() { <-turn }()
	case <-ctx.Done():
		return Outcome{}, ctx.Err()
	}

	command := exec.CommandContext(ctx, path, "preview") // #nosec G204 -- the name is fixed
	command.Stdin = bytes.NewReader(request)
	// The secrets of the control plane are in its environment.
	command.Env = []string{}
	answer, err := command.Output()
	var ended *exec.ExitError
	if errors.As(err, &ended) && ctx.Err() == nil {
		return Outcome{Error: &Error{Source: "result", Message: "the filter takes too long or too much memory"}}, nil
	}
	if err != nil {
		return Outcome{}, err
	}
	var outcome Outcome
	return outcome, json.Unmarshal(answer, &outcome)
}

// maxValid bounds what Validate remembers.
const maxValid = 1000

var valid = struct {
	sync.Mutex
	filters map[[sha256.Size]byte]bool
}{filters: map[[sha256.Size]byte]bool{}}

// Validate refuses a text that is not a filter. It accepts everything where the program
// is missing, as on the machine of a developer: the control plane and the gateways check
// it again. It remembers the filters that it accepted, because each change of a
// workspace validates all of it.
func Validate(value any) error {
	filter, ok := value.(string)
	if !ok {
		return nil
	}
	sum := sha256.Sum256([]byte(filter))
	valid.Lock()
	known := valid.filters[sum]
	valid.Unlock()
	if known {
		return nil
	}
	outcome, err := run(context.Background(), checks, Trial{Filter: filter})
	if errors.Is(err, ErrMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	if outcome.Error != nil {
		return outcome.Error
	}
	valid.Lock()
	defer valid.Unlock()
	if len(valid.filters) >= maxValid {
		clear(valid.filters)
	}
	valid.filters[sum] = true
	return nil
}
