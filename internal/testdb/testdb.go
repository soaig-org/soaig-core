// Package testdb gives each test an empty PostgreSQL database.
package testdb

import (
	"context"
	"crypto/rand"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// New creates a database on the server of SOAIG_TEST_DATABASE_URL, removes it
// at the end of the test, and returns its URL. The test is skipped without it.
func New(t testing.TB) string {
	t.Helper()
	server := os.Getenv("SOAIG_TEST_DATABASE_URL")
	if server == "" {
		t.Skip("SOAIG_TEST_DATABASE_URL is not set")
	}
	name := "soaig_test_" + strings.ToLower(rand.Text())
	execute(t, server, "CREATE DATABASE "+name)
	t.Cleanup(func() { execute(t, server, "DROP DATABASE "+name+" WITH (FORCE)") })

	address, err := url.Parse(server)
	if err != nil {
		t.Fatal(err)
	}
	address.Path = "/" + name
	return address.String()
}

func execute(t testing.TB, server, statement string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, statement); err != nil {
		t.Fatal(err)
	}
}
