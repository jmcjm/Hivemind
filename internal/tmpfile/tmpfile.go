// Package tmpfile creates temporary files the way mktemp(1) names them, for the atomic writes
// whose temporary names other code (and the bash hive) knows: .tmp.XXXXXX in a mailbox,
// meta.json.XXXXXX next to a drone's meta.
package tmpfile

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// Create makes dir/<prefix>XXXXXX, six random letters and digits, mode 0600, opened for writing.
func Create(dir, prefix string) (*os.File, error) {
	for range 100 {
		var b [6]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, err
		}
		for i := range b {
			b[i] = chars[int(b[i])%len(chars)]
		}
		f, err := os.OpenFile(filepath.Join(dir, prefix+string(b[:])), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return f, err
	}
	return nil, fmt.Errorf("cannot create a temporary file in %s", dir)
}

// Write writes data to path atomically: a temporary <base>.XXXXXX (prefix given) next to it,
// set to mode, renamed over path. Nothing is left behind on failure.
func Write(path, prefix string, data []byte, mode os.FileMode) error {
	f, err := Create(filepath.Dir(path), prefix)
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	if werr == nil && mode != 0o600 {
		werr = f.Chmod(mode)
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, path)
	}
	if werr != nil {
		os.Remove(tmp)
	}
	return werr
}

// Dir makes the directory dir/<prefix>XXXXXX, mode 0700, as mktemp -d does, and returns its path.
func Dir(dir, prefix string) (string, error) {
	for range 100 {
		var b [6]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		for i := range b {
			b[i] = chars[int(b[i])%len(chars)]
		}
		p := filepath.Join(dir, prefix+string(b[:]))
		err := os.Mkdir(p, 0o700)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return p, err
	}
	return "", fmt.Errorf("cannot create a temporary directory in %s", dir)
}
