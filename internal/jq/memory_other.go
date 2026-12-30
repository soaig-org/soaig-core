//go:build !linux

package jq

import "os"

// keep has nothing to do here: only a Linux runs the program of a package.
func keep([]byte) (*os.File, error) { return nil, ErrMissing }
