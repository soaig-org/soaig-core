// Package testjq lets the program of a test play soaig-mapper, which checks the filters: a
// program that is kept in memory cannot be a script.
package testjq

import (
	"bytes"
	"os"
	"syscall"
	"testing"
)

const separator = "\n#!soaig-mapper\n"

// Program returns a program that runs this script of the shell. The test needs a TestMain
// that calls Main.
func Program(t testing.TB, script string) []byte {
	t.Helper()
	file, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// The system ignores what comes after a program.
	return append(content, separator+script...)
}

// Main runs the tests, or the script of the program.
func Main(m *testing.M) {
	if len(os.Args) != 2 || os.Args[1] != "preview" {
		os.Exit(m.Run())
	}
	content, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		os.Exit(1)
	}
	_, script, _ := bytes.Cut(content[bytes.LastIndex(content, []byte(separator)):], []byte(separator))
	// In place of this process, so that who stops it also stops the script.
	if err := syscall.Exec("/bin/sh", []string{"sh", "-c", string(script)}, os.Environ()); err != nil { // #nosec G204 -- a test wrote it
		os.Exit(1)
	}
}
