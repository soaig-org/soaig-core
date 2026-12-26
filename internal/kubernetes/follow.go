package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// Object is what Follow can keep.
type Object interface{ Metadata() Meta }

const (
	pageSize = 100
	// watchTime ends each watch: the whole list is then read again, which corrects any mistake.
	watchTime = 5 * time.Minute
)

// Follow reads a collection, then its changes. changed receives all the objects each time.
// It returns when the changes stop coming, nil when it only is time to read everything again.
func Follow[T Object](ctx context.Context, c *Client, path string, changed func([]T)) error {
	objects, version, err := list[T](ctx, c, path)
	if err != nil {
		return err
	}
	changed(slices.Collect(maps.Values(objects)))
	ctx, cancel := context.WithTimeout(ctx, watchTime+requestTimeout)
	defer cancel()
	query := url.Values{"watch": {"1"}, "resourceVersion": {version}, "timeoutSeconds": {strconv.Itoa(int(watchTime.Seconds()))}}
	response, err := c.send(ctx, c.watching, http.MethodGet, path+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	return readChanges(json.NewDecoder(response.Body), objects, changed)
}

// list reads every page of a collection, and the version from which to follow it.
func list[T Object](ctx context.Context, c *Client, path string) (map[string]T, string, error) {
	objects := map[string]T{}
	query := url.Values{"limit": {strconv.Itoa(pageSize)}}
	for {
		var page struct {
			Metadata struct {
				ResourceVersion string `json:"resourceVersion"`
				Continue        string `json:"continue"`
			} `json:"metadata"`
			Items []T `json:"items"`
		}
		if err := c.call(ctx, http.MethodGet, path+"?"+query.Encode(), nil, &page); err != nil {
			return nil, "", err
		}
		for _, item := range page.Items {
			objects[item.Metadata().Key()] = item
		}
		if page.Metadata.Continue == "" {
			return objects, page.Metadata.ResourceVersion, nil
		}
		query.Set("continue", page.Metadata.Continue)
	}
}

// readChanges applies each change to the objects, until there is no more.
func readChanges[T Object](changes *json.Decoder, objects map[string]T, changed func([]T)) error {
	for {
		var change struct {
			Type   string          `json:"type"`
			Object json.RawMessage `json:"object"`
		}
		if err := changes.Decode(&change); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if change.Type == "ERROR" { // the version is too old, for example
			return errors.New("following the changes: " + reason(change.Object))
		}
		var object T
		if err := json.Unmarshal(change.Object, &object); err != nil {
			return err
		}
		if key := object.Metadata().Key(); change.Type == "DELETED" {
			delete(objects, key)
		} else {
			objects[key] = object
		}
		changed(slices.Collect(maps.Values(objects)))
	}
}
