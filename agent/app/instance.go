package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	instanceFile    = "instance"
	instanceIDBytes = 8
)

// instance tells this gateway apart from the others of its cluster. It is drawn
// at the first start, and kept beside the snapshot.
type instance struct {
	id string
	// moved is true when the snapshot on disk is the one of another cluster: it
	// must be replaced whatever its version is.
	moved bool
}

// loadInstance reads the file, or creates it. It holds the identifier, then the
// cluster that the snapshot comes from.
func loadInstance(dir, cluster string) (instance, error) {
	name := filepath.Join(dir, instanceFile)
	content, err := os.ReadFile(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return instance{}, err
	}
	id, previous, _ := strings.Cut(string(content), " ")
	if id != "" && previous == cluster {
		return instance{id: id}, nil
	}
	if id == "" {
		random := make([]byte, instanceIDBytes)
		_, _ = rand.Read(random) // never fails
		id = hex.EncodeToString(random)
	}
	return instance{id: id, moved: previous != cluster}, nil
}

// settle remembers the cluster of the snapshot that the gateway just loaded.
func (i *instance) settle(dir, cluster string) error {
	if err := writeAtomic(filepath.Join(dir, instanceFile), []byte(i.id+" "+cluster)); err != nil {
		return err
	}
	i.moved = false
	return nil
}
