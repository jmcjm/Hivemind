package guard

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
)

// One drone's turn ends, in order. Its turn is held once per limit, and not when it has reported its brief: that
// would replace the report with a handoff for finished work.
func TestTurn(t *testing.T) {
	dir := t.TempDir()
	put := func(name, text string, age time.Duration) {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(text), 0o644)
		at := time.Now().Add(-age)
		os.Chtimes(p, at, at)
	}
	cfg, _ := config.LoadEnv(func(k string) (string, bool) { return "100k", k == "HIVE_DRONE_WARN_TOKENS" })
	put("brief.md", "# Job\n", time.Hour)
	for _, c := range []struct {
		name   string
		before func()
		tokens int64
		held   bool
	}{
		{"under the limit", func() {}, 99_000, false},
		{"over it", func() {}, 100_000, true},
		{"over it still", func() {}, 120_000, false},
		{"back under it after a /clear", func() {}, 10_000, false},
		{"over it again", func() {}, 101_000, true},
		{"a brief with a higher limit", func() { put("brief.md", "# Job\nContext: 200k\n", time.Hour) }, 150_000, false},
		{"over that one, its report written", func() { put("report.md", "STATUS: DONE\n", 0) }, 210_000, false},
		{"over another, with the report of an earlier brief", func() {
			put("brief.md", "# Job\nContext: 300k\n", time.Hour)
			put("report.md", "STATUS: DONE\n", 2*time.Hour)
		}, 310_000, true},
		{"no limit", func() { put("brief.md", "# Job\nContext: large\n", time.Hour) }, 900_000, false},
	} {
		c.before()
		if held := Turn(cfg, dir, c.tokens) != ""; held != c.held {
			t.Errorf("%s: held %v", c.name, held)
		}
	}
}
