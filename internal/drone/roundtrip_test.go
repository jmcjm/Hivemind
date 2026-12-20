package drone

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixtures in testdata were written by the bash hive, before it left this repository: meta.json as
// its spawn wrote it (Python, indent=1, ASCII), and the same files after its meta_set (jq).

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMetaAsSpawnWroteIt(t *testing.T) {
	for _, name := range []string{"spawn-tab.json", "spawn-workspace.json"} {
		want := read(t, name)
		m, err := ParseMeta(want)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := m.Python(); !bytes.Equal(got, want) {
			t.Errorf("%s: Go writes\n%s\nbash wrote\n%s", name, got, want)
		}
	}
}

func TestSetMetaAsMetaSetWroteIt(t *testing.T) {
	for _, tc := range []struct{ in, args, want string }{
		{"spawn-tab.json", "set-tab.args", "set-tab.json"},
		{"set-tab.json", "set-tab-again.args", "set-tab-again.json"},
		{"unknown.json", "set-unknown.args", "set-unknown.json"},
	} {
		p := filepath.Join(t.TempDir(), "meta.json")
		if err := os.WriteFile(p, read(t, tc.in), 0o640); err != nil {
			t.Fatal(err)
		}
		kv := strings.Split(strings.TrimSuffix(string(read(t, tc.args)), "\x00"), "\x00")
		if err := SetMeta(p, kv...); err != nil {
			t.Fatalf("SetMeta %s: %v", tc.in, err)
		}
		got, _ := os.ReadFile(p)
		if want := read(t, tc.want); !bytes.Equal(got, want) {
			t.Errorf("%s + %q: Go wrote\n%s\nbash meta_set wrote\n%s", tc.in, kv, got, want)
		}
		if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o640 {
			t.Errorf("mode %v after SetMeta, want the file's own 0640", fi.Mode().Perm())
		}
		if left, _ := filepath.Glob(p + ".*"); len(left) > 0 {
			t.Errorf("temporary files left: %v", left)
		}
	}
}

// meta_get printed str() of a member: what the callers compare against.
func TestMetaGetLikeMetaGet(t *testing.T) {
	m, err := ParseMeta(read(t, "unknown.json"))
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"adopted": "True", "name": "kafka", "missing": "", "n": "-0.0", "big": "123456789012345678901"} {
		if got := m.Get(key); got != want {
			t.Errorf("Get(%q) = %q, want %q", key, got, want)
		}
	}
}
