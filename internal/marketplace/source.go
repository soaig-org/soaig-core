package marketplace

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Official is the address of the catalog of Soaig.
const Official = "https://raw.githubusercontent.com/soaig-org/soaig-marketplace/main/marketplace.json"

// CatalogName is the file of the catalog in a folder.
const CatalogName = "marketplace.json"

const (
	maxCatalogSize = 8 << 20
	maxPackageSize = 128 << 20
	timeout        = 2 * time.Minute
)

// Source is where the catalog and the packages are read: the address of a catalog, or a
// folder that holds it with the packages, for a network without access to the Internet.
type Source string

func (s Source) isAddress() bool { return strings.Contains(string(s), "://") }

// Catalog reads the catalog.
func (s Source) Catalog(ctx context.Context) (*Catalog, error) {
	content, err := s.read(ctx, string(s), CatalogName, maxCatalogSize)
	if err != nil {
		return nil, err
	}
	return ParseCatalog(content)
}

// Package reads the archive of a release, which is not checked yet.
func (s Source) Package(ctx context.Context, r *Release) ([]byte, error) {
	return s.read(ctx, r.Package.URL, path.Base(r.Package.URL), min(r.Package.Size, maxPackageSize))
}

// read downloads an address, or reads the file of this name in the folder.
func (s Source) read(ctx context.Context, address, name string, limit int64) ([]byte, error) {
	if !s.isAddress() {
		file := filepath.Join(string(s), name)
		input, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		defer func() { _ = input.Close() }()
		return readAll(input, file, limit)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return nil, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answers %s", address, response.Status)
	}
	return readAll(response.Body, address, limit)
}

func readAll(input io.Reader, name string, limit int64) ([]byte, error) {
	content, err := io.ReadAll(io.LimitReader(input, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if int64(len(content)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", name, limit)
	}
	return content, nil
}
