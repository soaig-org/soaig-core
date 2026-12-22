package waf

import (
	"bytes"
	"errors"
	"strings"
)

// Request is what the client sent to the gateway.
type Request struct {
	Method, Target, Protocol string
	Headers                  []Header
	Body                     []byte
}

// Header is one line. A repeated header has several of them.
type Header struct {
	Name, Value string
}

// ParseRequest reads the text written by the plugin: the request line, a line for
// each header, an empty line, then the body. nginx already refused the names and the
// values that hold a line break. net/http cannot read it: it corrects or refuses
// what the rules must see as it was sent.
func ParseRequest(text []byte) (*Request, error) {
	head, body, found := bytes.Cut(text, []byte("\n\n"))
	if !found {
		return nil, errors.New("the headers have no end")
	}
	lines := strings.Split(string(head), "\n")
	method, rest, _ := strings.Cut(lines[0], " ")
	space := strings.LastIndexByte(rest, ' ')
	if space < 0 {
		return nil, errors.New("the request line is not complete")
	}
	request := &Request{Method: method, Target: rest[:space], Protocol: rest[space+1:], Body: body}
	for _, line := range lines[1:] {
		name, value, _ := strings.Cut(line, ": ")
		request.Headers = append(request.Headers, Header{Name: name, Value: value})
	}
	return request, nil
}
