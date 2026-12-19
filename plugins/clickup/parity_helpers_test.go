package clickup

// Helpers of the parity tests: the library calls tests/clickup/test-clickup.sh made by sourcing
// clickup.sh (spec §4.13.2) cannot run against a binary, so they run here, against the same fake
// (internal/clickupfake) the suite's Go mode starts as fakecu.

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/clickupfake"
)

// parityWorld is a throwaway HIVE_DIR with a ClickUp config and taxonomy, and a fake ClickUp dir.
type parityWorld struct {
	hive, fake string
	cfg        *Config
}

func newParityWorld(t *testing.T) *parityWorld {
	t.Helper()
	root := t.TempDir()
	w := &parityWorld{hive: filepath.Join(root, "hive"), fake: filepath.Join(root, "cu")}
	for _, d := range []string{filepath.Join(w.hive, "clickup"), filepath.Join(w.fake, "tasks"), filepath.Join(w.fake, "comments")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	token := filepath.Join(root, "token")
	writeFile(t, token, clickupfake.Token+"\n")
	writeFile(t, filepath.Join(w.hive, "clickup", "config"), strings.Join([]string{
		"workspace = 1234567", "space = 7654321", "list = 9012345678", "token_file = " + token,
		"status_early = backlog | ready", "status_active = ready | in progress | in review",
		"status_closed = done | cancelled", "status_start = in progress", "status_done = done", "",
	}, "\n"))
	writeFile(t, filepath.Join(w.hive, "clickup", "taxonomy.tsv"), strings.Join([]string{
		"kind\ttag\tdefinition\tepic\tdefault front",
		"front\tfront-default\tdefault front\t\tdefault",
		"module\tmod-cache\tthe cache\t\tdefault",
		"area\tarea-other\tother\t\tdefault", "",
	}, "\n"))
	writeFile(t, filepath.Join(w.fake, "statuses.json"),
		`[{"status":"backlog","type":"open"},{"status":"in progress","type":"custom"},{"status":"done","type":"closed"}]`+"\n")
	writeFile(t, filepath.Join(w.fake, "space-tags.json"), "[]\n")
	cfg, err := LoadConfig(w.hive)
	if err != nil {
		t.Fatal(err)
	}
	w.cfg = cfg
	return w
}

// client is a ready client against the fake served by h (nil: the fake itself), its waits skipped.
func (w *parityWorld) client(t *testing.T, h http.Handler) *Client {
	t.Helper()
	if h == nil {
		h = clickupfake.New(w.fake)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := NewClient(w.cfg)
	c.Base = srv.URL + clickupfake.Prefix
	c.sleep = func(time.Duration) {}
	if err := c.Ready(); err != nil {
		t.Fatal(err)
	}
	return c
}

// requests are the lines of the fake's requests.log.
func (w *parityWorld) requests(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(w.fake, "requests.log"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// countPrefix counts the lines that start with p.
func countPrefix(lines []string, p string) int {
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, p) {
			n++
		}
	}
	return n
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
