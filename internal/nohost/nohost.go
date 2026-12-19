// Package nohost keeps the machine's own programs out of a package's tests where a CI runner has
// none of them: a test that passes only because herdr happens to be installed here fails there.
package nohost

import (
	"os"
	"path/filepath"
	"strings"
)

// HideHerdr replaces every PATH directory that holds a herdr with a mirror of its other entries
// (symlinks), so a test reaches herdr only through a stand-in it puts on PATH itself, as on a
// runner with no herdr installed. Call it from TestMain; the returned func removes the mirrors.
func HideHerdr() (cleanup func()) {
	var dirs, mirrors []string
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if fi, err := os.Stat(filepath.Join(d, "herdr")); err == nil && !fi.IsDir() {
			if m, err := mirror(d); err == nil {
				mirrors = append(mirrors, m)
				d = m
			}
		}
		dirs = append(dirs, d)
	}
	os.Setenv("PATH", strings.Join(dirs, string(os.PathListSeparator)))
	return func() {
		for _, m := range mirrors {
			os.RemoveAll(m)
		}
	}
}

func mirror(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	m, err := os.MkdirTemp("", "path-without-herdr-")
	if err != nil {
		return "", err
	}
	for _, en := range entries {
		if en.Name() != "herdr" {
			os.Symlink(filepath.Join(dir, en.Name()), filepath.Join(m, en.Name()))
		}
	}
	return m, nil
}
