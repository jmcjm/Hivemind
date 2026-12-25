package clickup

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/clickupfake"
)

// The suite's section "hc-hive task: a catch-up overlapping a slow full refresh of clickup-sync"
// (test-clickup.sh, bash mode): the catch-up's cache is 50 s old and has the task in progress; a
// full refresh of the sync began 200 s ago, when the task was still in the backlog, and writes its
// cache, stamped then, while the catch-up lists the changes. Bash overrode cu_space_rows; here the
// fake's answer to the listing lands that cache first.
func TestParityCatchupOverlappingSlowFullRefresh(t *testing.T) {
	w := newParityWorld(t)
	dir := w.cfg.Dir
	now := time.Now()
	rows := func(status string) string {
		return rowHeader + "\ntcu009\t" + status + "\t\t\tcache\t\tCache: a race\t-\n"
	}
	reg, sync, full := filepath.Join(dir, "registry.tsv"), filepath.Join(dir, "sync.tsv"), filepath.Join(dir, "registry.full")
	writeFile(t, reg, rows("in progress"))
	writeFile(t, sync, rows("backlog"))
	writeFile(t, full, "")
	for f, ago := range map[string]time.Duration{reg: 50 * time.Second, sync: 200 * time.Second, full: 200 * time.Second} {
		if err := os.Chtimes(f, now.Add(-ago), now.Add(-ago)); err != nil {
			t.Fatal(err)
		}
	}

	fake := clickupfake.New(w.fake)
	landed := false
	c := w.client(t, http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, clickupfake.Prefix+"/team/") && !landed {
			landed = true
			if err := os.Rename(sync, reg); err != nil {
				t.Errorf("the slow refresh could not land: %v", err)
			}
		}
		fake.ServeHTTP(rw, r)
	}))
	if err := c.Catchup(); err != nil {
		t.Fatalf("Catchup: %v", err)
	}
	if !landed {
		t.Fatal("the catch-up listed no changes: the race never happened (did it run a full refresh?)")
	}
	got := ""
	for _, r := range c.Registry().Rows() {
		if r.ID == "tcu009" {
			got = r.Status
		}
	}
	// the cache written meanwhile does not bring the task's old status back
	if got != "in progress" {
		t.Errorf("tcu009 in the cache: %q, want %q", got, "in progress")
	}
}
