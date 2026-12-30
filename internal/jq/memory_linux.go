package jq

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// keep puts a program in memory, where the kernel can start it.
func keep(content []byte) (*os.File, error) {
	descriptor, err := unix.MemfdCreate(name, unix.MFD_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("keeping %s in memory: %w", name, err)
	}
	file := os.NewFile(uintptr(descriptor), fmt.Sprintf("/proc/self/fd/%d", descriptor)) // #nosec G115 -- it is positive
	if _, err := file.Write(content); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}
