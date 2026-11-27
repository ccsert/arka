package crypto

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
)

// DevelopmentKey persists a random per-installation key outside the database.
// Hard-link installation makes concurrent first starts observe one complete file.
func DevelopmentKey(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "credential.key")
	load := func() (string, error) { raw, err := os.ReadFile(path); return string(raw), err }
	key, err := load()
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	f, err := os.CreateTemp(dir, ".credential-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	var raw [32]byte
	rand.Read(raw[:])
	encoded := base64.StdEncoding.EncodeToString(raw[:])
	if _, err = f.WriteString(encoded); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err = os.Link(f.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	return load()
}
