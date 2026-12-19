package accounts

import (
	"os"
	"path/filepath"
	"testing"
)

// TestCacheBytesMatchPython: a cache written by bash, hand-edited with wrong types, repeated keys,
// floats and escapes, read and written back with two fresh measurements added, comes out byte for
// byte as the Python engine of the bash hive wrote it (testdata/cache-out.json was produced by that
// engine from testdata/cache-in.json and the same two panels), plus the "model_weeks" lists that
// engine does not know: the per-model weeks of a fresh panel, and a hand-written list read back
// without its malformed items.
func TestCacheBytesMatchPython(t *testing.T) {
	dir := t.TempDir()
	in, err := os.ReadFile("testdata/cache-in.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "usage-cache.json")
	if err := os.WriteFile(path, in, 0o600); err != nil {
		t.Fatal(err)
	}
	c := LoadCache(path)
	for _, p := range []struct {
		name, fixture string
		at            int64
	}{{"fresh", "panel-week-only.txt", 1762267200}, {"new", "panel-settled.txt", 1760000000}} {
		text, err := os.ReadFile(filepath.Join("..", "..", "tests", "accounts", "fixtures", p.fixture))
		if err != nil {
			t.Fatal(err)
		}
		panel, why := ParsePanel(string(text), p.at)
		if why != "" {
			t.Fatalf("%s: %s", p.fixture, why)
		}
		c.Set(p.name, panel.Entry())
	}
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	want, _ := os.ReadFile("testdata/cache-out.json")
	if string(got) != string(want) {
		t.Errorf("cache bytes differ from the Python engine's\n got:\n%s\nwant:\n%s", got, want)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600 as Python's mkstemp left it", fi.Mode().Perm())
	}
	if m, _ := filepath.Glob(filepath.Join(dir, ".usage-cache.*")); len(m) != 0 {
		t.Errorf("temporary files left: %v", m)
	}
}
