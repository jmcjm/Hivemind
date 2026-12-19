package paths

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/config"
)

// A removal through Machine.RemoveAll takes one entry of a directory and never anything that holds
// the swarm: ".", "..", an empty name, a name with a slash, HIVE_DIR, a front's directory or its
// drones/ and mail/, nor a directory above HIVE_DIR.
func TestRemoveAllRefusesWhatHoldsTheSwarm(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "hive")
	for _, p := range []string{"drones/a/work", "mail/a", "mail/.archive", "tmp/a.x", "archive",
		"fronts/web/drones/b", "fronts/web/mail/b", "rules", "coord"} {
		if err := os.MkdirAll(filepath.Join(dir, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.Symlink(filepath.Join(dir, "fronts", "web"), filepath.Join(dir, "tmp", "link-to-front"))
	cfg, err := config.LoadEnv(func(k string) (string, bool) {
		switch k {
		case "HIVE_DIR":
			return dir, true
		case "HOME":
			return home, true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	m := NewMachine(cfg)
	web := m.Front("web")
	def := m.Front("")

	refused := []struct{ dir, name string }{
		{def.Drones, ""},
		{def.Drones, "."},
		{def.Drones, ".."},
		{def.Drones, "a/.."},
		{def.Drones, "a/work"},
		{def.Mail, ".."},
		{def.Mail, ".archive"},
		{dir, "drones"},
		{dir, "mail"},
		{dir, "tmp"},
		{dir, "archive"},
		{dir, "fronts"},
		{dir, "rules"},
		{dir, "coord"},
		{m.Fronts, "web"},
		{web.Dir, "drones"},
		{web.Dir, "mail"},
		{web.Drones, ".."},
		{home, "hive"}, // HIVE_DIR itself
		{filepath.Dir(home), filepath.Base(home)},                       // above HIVE_DIR
		{"/", strings.SplitN(strings.TrimPrefix(home, "/"), "/", 2)[0]}, // the root's entry above HIVE_DIR, never a real system directory
		{web.Drones + "/../..", "."},
		{m.Fronts + "/../tmp/..", "fronts"}, // the parent spelled through ".."
	}
	for _, c := range refused {
		if err := m.RemoveAll(c.dir, c.name); !errors.Is(err, ErrProtected) {
			t.Errorf("RemoveAll(%q, %q) = %v, want ErrProtected", c.dir, c.name, err)
		}
	}
	for _, p := range []string{dir, web.Dir, def.Drones, web.Mail, filepath.Join(dir, "rules")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s is gone after the refused removals", p)
		}
	}

	allowed := []struct{ dir, name string }{
		{def.Drones, "a"},
		{def.Mail, "a"},
		{m.Tmp, "a.x"},
		{web.Drones, "b"},
		{web.Mail, "b"},
		{def.Drones, "missing"},
		{m.Tmp, "link-to-front"}, // the link goes, not the front it points to
	}
	for _, c := range allowed {
		if err := m.RemoveAll(c.dir, c.name); err != nil {
			t.Errorf("RemoveAll(%q, %q) = %v, want it removed", c.dir, c.name, err)
		}
		if _, err := os.Lstat(filepath.Join(c.dir, c.name)); err == nil {
			t.Errorf("%s/%s still there", c.dir, c.name)
		}
	}
	if _, err := os.Stat(filepath.Join(web.Dir, "drones")); err != nil {
		t.Error("removing a link to a front removed the front")
	}
	if err := m.RemovePath(filepath.Join(m.Tmp, "..")); !errors.Is(err, ErrProtected) {
		t.Errorf("RemovePath(tmp/..) = %v, want ErrProtected", err)
	}
}
