package cli

import (
	"os"
	"testing"

	"github.com/jmcjm/Hivemind/internal/nohost"
)

// The machine's herdr is hidden from these tests: a GitHub runner has none, and a test that
// reached the installed one would pass here and fail there. So is the session they run in.
func TestMain(m *testing.M) {
	nohost.DropSession()
	cleanup := nohost.HideHerdr()
	code := m.Run()
	cleanup()
	os.Exit(code)
}
