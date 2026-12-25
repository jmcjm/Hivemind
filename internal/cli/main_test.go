package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/nohost"
)

// goEnv is the go tool's module and build caches as the machine has them, read before a test
// moves HOME: a build under a test's HOME would fill a module cache nobody can delete.
var goEnv = func() []string {
	out, err := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "env", "GOMODCACHE", "GOCACHE").Output()
	f := strings.Fields(string(out))
	if err != nil || len(f) != 2 {
		return nil
	}
	return []string{"GOMODCACHE=" + f[0], "GOCACHE=" + f[1]}
}()

// The machine's herdr is hidden from these tests: a GitHub runner has none, and a test that
// reached the installed one would pass here and fail there. So is the session they run in.
func TestMain(m *testing.M) {
	nohost.DropSession()
	cleanup := nohost.HideHerdr()
	// Tests build stand-ins under a throwaway HOME: without the real caches named, each of those
	// builds would compile the standard library again.
	for _, kv := range goEnv {
		k, v, _ := strings.Cut(kv, "=")
		os.Setenv(k, v)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}
