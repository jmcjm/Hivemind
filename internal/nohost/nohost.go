// Package nohost keeps the machine's own programs and the caller's session out of a package's tests
// where a CI runner has none of them: a test that passes only because herdr happens to be installed
// here fails there, and one started from a drone's terminal must not act as that drone.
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

// sessionPrefixes name what a swarm terminal and the agent in it put into the environment.
var sessionPrefixes = []string{"HIVE_", "HC_", "HERDR_", "OSC7577_", "CLAUDE", "CODEX_", "OPENCODE_"}

// DropSession unsets every variable of the session the tests were started from: its role, drone and
// front, and the live swarm's HIVE_DIR. Call it from TestMain; a test sets what it needs itself.
func DropSession() {
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		for _, p := range sessionPrefixes {
			if strings.HasPrefix(k, p) {
				os.Unsetenv(k)
			}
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
