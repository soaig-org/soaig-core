// Package jq checks and tries the filters of the plugin data-mapper, with the program
// that runs them in the gateways: the one of its package.
package jq

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
)

// File is where the program is in the folder of the plugin.
const File = "bin/" + name

const name = "soaig-mapper"

// ErrMissing means that there is no program.
var ErrMissing = errors.New(name + " is not installed")

// Program runs filters. Without content, it is the one of the image, if any.
type Program struct {
	// file keeps the program in memory. It is nil for the one of the image.
	file *os.File

	mutex sync.Mutex
	// valid holds the hashes of the filters that this program accepted.
	valid map[[sha256.Size]byte]bool
}

// New prepares the program of a package. It stays in memory: the control plane may have no
// folder where a program can run. Without content, it returns the one of the image.
func New(content []byte) (*Program, error) {
	p := &Program{valid: map[[sha256.Size]byte]bool{}}
	if content == nil {
		return p, nil
	}
	var err error
	p.file, err = keep(content)
	return p, err
}

func (p *Program) path() (string, error) {
	if p.file != nil {
		return p.file.Name(), nil
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", ErrMissing
	}
	return path, nil
}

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
func (p *Program) Try(ctx context.Context, trial Trial) (Outcome, error) {
	return p.run(ctx, examples, trial)
}

func (p *Program) run(ctx context.Context, turn chan struct{}, trial Trial) (Outcome, error) {
	path, err := p.path()
	if err != nil {
		return Outcome{}, err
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
	runtime.KeepAlive(p.file) // closed with its last user, it cannot be started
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

// Validate refuses a text that is not a filter. It accepts everything where the program
// is missing, as on the machine of a developer: the control plane checks it again. It
// remembers the filters that it accepted, because each change of a workspace validates
// all of it.
func (p *Program) Validate(value any) error {
	filter, ok := value.(string)
	if !ok {
		return nil
	}
	sum := sha256.Sum256([]byte(filter))
	p.mutex.Lock()
	known := p.valid[sum]
	p.mutex.Unlock()
	if known {
		return nil
	}
	outcome, err := p.run(context.Background(), checks, Trial{Filter: filter})
	if errors.Is(err, ErrMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	if outcome.Error != nil {
		return outcome.Error
	}
	p.mutex.Lock()
	defer p.mutex.Unlock()
	if len(p.valid) >= maxValid {
		clear(p.valid)
	}
	p.valid[sum] = true
	return nil
}
