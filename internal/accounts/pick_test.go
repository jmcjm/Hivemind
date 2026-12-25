package accounts

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// A revived drone keeps its account while that has room, and leaves it only for one that sees the
// session's transcript. The measurements are fresh, so nothing is measured.
func TestPickForARevivedDrone(t *testing.T) {
	cases := []struct {
		name, own, conf string
		cache           []string
		want, reason    string // no want: refused
	}{
		{"a better priority elsewhere is no reason to move", "beta", three,
			[]string{"alpha:60:0:-:0:432000", "beta:60:5:3600:5:432000", "default:60:0:-:0:432000"},
			"beta", "session 5%, week 5%, under its threshold (week 90%)"},
		{"off a full account", "beta", three,
			[]string{"alpha:60:0:-:0:432000", "beta:60:100:3600:5:432000", "default:60:0:-:0:432000"},
			"alpha", "beta has no room (UNAVAILABLE: session 100%); alpha: prio 1"},
		{"off a disabled account", "beta", strings.Replace(three, "prio=2 ", "prio=2 disabled ", 1),
			[]string{"alpha:60:0:-:0:432000", "beta:60:0:-:0:432000", "default:60:0:-:0:432000"},
			"alpha", "beta has no room (disabled); alpha: prio 1"},
		{"over its threshold with nowhere better to go: the last resort is its own", "beta", three,
			[]string{"alpha:60:100:3600:0:432000", "beta:60:0:-:95:432000", "default:60:100:3600:0:432000"},
			"beta", "LAST RESORT"},
		{"past an account that does not see the transcript", "beta", strings.Replace(three, "alpha ", "blind ", 1),
			[]string{"blind:60:0:-:0:432000", "beta:60:100:3600:0:432000", "default:60:0:-:0:432000"},
			"default", "blind does not see session s1"},
		{"the only one with room does not see the transcript: refused", "beta", strings.Replace(three, "alpha ", "blind ", 1),
			[]string{"blind:60:0:-:0:432000", "beta:60:100:3600:0:432000", "default:60:100:3600:0:432000"}, "", ""},
		{"one that accounts.conf does not list stays", "alpha", strings.Replace(three, "alpha ", "blind ", 1),
			[]string{"blind:60:0:-:0:432000", "beta:60:0:-:0:432000", "default:60:0:-:0:432000"}, "alpha", "alpha is not in accounts.conf"},
		{"no account has room: refused", "beta", three,
			[]string{"alpha:60:100:3600:0:432000", "beta:60:100:3600:0:432000", "default:60:100:3600:0:432000"}, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home, dir := t.TempDir(), t.TempDir()
			write := func(path, text string) {
				os.MkdirAll(filepath.Dir(path), 0o700)
				if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(home, ".claude/projects/-w/s1.jsonl"), "")
			for _, a := range []string{"alpha", "beta", "blind"} {
				d := filepath.Join(home, ".claude-"+a)
				write(filepath.Join(d, ".credentials.json"), "{}")
				write(filepath.Join(d, ".claude.json"), `{"hasCompletedOnboarding":true}`)
				if a != "blind" {
					os.Symlink(filepath.Join(home, ".claude/projects"), filepath.Join(d, "projects"))
				}
			}
			write(filepath.Join(dir, "accounts.conf"), c.conf)
			cfg, err := config.LoadEnv(func(k string) (string, bool) {
				v, ok := map[string]string{"HOME": home, "HIVE_DIR": dir}[k]
				return v, ok
			})
			if err != nil {
				t.Fatal(err)
			}
			e := New(cfg, paths.NewMachine(cfg), io.Discard)
			e.Now = func() time.Time { return time.Unix(now, 0) }
			if err := cacheOf(t, c.cache...).Save(e.Cache); err != nil {
				t.Fatal(err)
			}
			got, reason, err := e.Pick("s1", c.own)
			if got != c.want || !strings.Contains(reason, c.reason) || (err != nil) != (c.want == "") {
				t.Errorf("got %q %q %v, want %q with %q", got, reason, err, c.want, c.reason)
			}
		})
	}
}
