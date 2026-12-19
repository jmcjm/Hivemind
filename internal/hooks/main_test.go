package hooks

import (
	"os"
	"testing"

	"github.com/jmcjm/Hivemind/internal/nohost"
)

// The machine's herdr is hidden from these tests: a GitHub runner has none, and a test that
// reached the installed one would pass here and fail there.
func TestMain(m *testing.M) {
	cleanup := nohost.HideHerdr()
	code := m.Run()
	cleanup()
	os.Exit(code)
}
