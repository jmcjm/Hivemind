package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/nohost"
)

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
