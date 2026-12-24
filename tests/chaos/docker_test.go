//go:build integration

package chaos

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// docker speaks to the Docker daemon of the stack.
var docker = &http.Client{Timeout: time.Minute, Transport: &http.Transport{
	DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", "/var/run/docker.sock")
	},
}}

func dockerCall(method, path string, body, answer any) error {
	content, err := json.Marshal(body)
	if err != nil {
		return err
	}
	request, err := http.NewRequest(method, "http://docker"+path, bytes.NewReader(content))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := docker.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	content, err = io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	// 304: the container is already in this state.
	if response.StatusCode >= 400 {
		return fmt.Errorf("%s %s: %d %s", method, path, response.StatusCode, content)
	}
	if raw, ok := answer.(*[]byte); ok {
		*raw = content
	} else if answer != nil {
		return json.Unmarshal(content, answer)
	}
	return nil
}

// container is a service of the stack.
type container struct{ service, id string }

func findContainer(service string) (container, error) {
	filters := fmt.Sprintf(`{"label":["com.docker.compose.project=soaig","com.docker.compose.service=%s","com.docker.compose.oneoff=False"]}`, service)
	var found []struct{ ID string }
	err := dockerCall("GET", "/containers/json?all=1&filters="+url.QueryEscape(filters), nil, &found)
	if err == nil && len(found) != 1 {
		err = fmt.Errorf("%d containers for %s", len(found), service)
	}
	if err != nil {
		return container{}, err
	}
	return container{service, found[0].ID}, nil
}

// do runs an action of Docker: start, kill, pause or unpause.
func (c container) do(action string) error {
	return dockerCall("POST", "/containers/"+c.id+"/"+action, nil, nil)
}

// shell runs a command inside the container. Its status is lost: the traffic says
// whether it did something.
func (c container) shell(script string) error {
	var created struct{ ID string }
	command := map[string]any{"Cmd": []string{"sh", "-c", script}, "AttachStdout": true, "AttachStderr": true}
	if err := dockerCall("POST", "/containers/"+c.id+"/exec", command, &created); err != nil {
		return err
	}
	if err := dockerCall("POST", "/exec/"+created.ID+"/start", map[string]any{}, new([]byte)); err != nil {
		return err
	}
	var result struct{ ExitCode int }
	if err := dockerCall("GET", "/exec/"+created.ID+"/json", nil, &result); err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("%s: status %d of: %s", c.service, result.ExitCode, script)
	}
	return nil
}

// bugs returns the lines of the log that no failure around a program explains.
func (c container) bugs(since time.Time) ([]string, error) {
	var log []byte
	err := dockerCall("GET", fmt.Sprintf("/containers/%s/logs?stdout=1&stderr=1&since=%d", c.id, since.Unix()), nil, &log)
	var found []string
	for line := range strings.Lines(string(log)) {
		for _, sign := range []string{"runtime error", "attempt to ", "bad argument", "panic", "stack traceback", "signal 11", "no memory"} {
			if strings.Contains(line, sign) {
				found = append(found, c.service+": "+strings.TrimSpace(line))
				break
			}
		}
	}
	return found, err
}

// ranOutOfMemory tells whether the kernel killed the container.
func (c container) ranOutOfMemory() (bool, error) {
	var state struct{ State struct{ OOMKilled bool } }
	err := dockerCall("GET", "/containers/"+c.id+"/json", nil, &state)
	return state.State.OOMKilled, err
}
