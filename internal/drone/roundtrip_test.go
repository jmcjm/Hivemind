package drone

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixtures in testdata were written by the first hive, a bash program: a meta.json, and what jq made of it when
// it set members.

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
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
