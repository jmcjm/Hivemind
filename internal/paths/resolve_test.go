package paths

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jmcjm/Hivemind/internal/config"
)

// hive builds a HIVE_DIR on disk: a default front with coordinator pane p0, a front "web" with
// coordinator pane p1, a front "ops" without one, and junk under fronts/ that is not a front.
func hive(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	for _, p := range []string{"fronts/web", "fronts/ops", "fronts/Not_A_Front", "fronts/default"} {
		if err := os.MkdirAll(filepath.Join(d, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(d, "coord.pane"), "p0\n")
	write(t, filepath.Join(d, "fronts/web/coord.pane"), "p1\n")
	write(t, filepath.Join(d, "fronts/Not_A_Front/coord.pane"), "p9\n")
	write(t, filepath.Join(d, "fronts/default/coord.pane"), "p8\n")
	return d
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, env map[string]string) *config.Config {
	t.Helper()
	c, err := config.LoadEnv(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestResolve(t *testing.T) {
	unset := "\x00"
	cases := []struct {
		name      string
		args      Args
		env       map[string]string // unset marks a variable as absent
		noFronts  bool              // remove HIVE_DIR/fronts
		want      string
		named     bool
		pinnedOff bool // PinnedElsewhere
		err       string
	}{
		{name: "nothing: default", want: ""},
		{name: "flag", args: Args{Flag: "web", FlagSet: true}, want: "web", named: true},
		{name: "flag default", args: Args{Flag: "default", FlagSet: true}, env: map[string]string{"HIVE_FRONT": "web"}, want: "", named: true, pinnedOff: true},
		{name: "flag beats env", args: Args{Flag: "ops", FlagSet: true}, env: map[string]string{"HIVE_FRONT": "web"}, want: "ops", named: true, pinnedOff: true},
		{name: "env", env: map[string]string{"HIVE_FRONT": "web"}, want: "web", named: true},
		{name: "env empty is named default", env: map[string]string{"HIVE_FRONT": "", "HERDR_PANE_ID": "p1"}, want: "", named: true},
		{name: "env beats pane", env: map[string]string{"HIVE_FRONT": "ops", "HERDR_PANE_ID": "p1"}, want: "ops", named: true},
		{name: "pane", env: map[string]string{"HERDR_PANE_ID": "p1"}, want: "web"},
		{name: "pane of default front", env: map[string]string{"HERDR_PANE_ID": "p0"}, want: ""},
		{name: "pane unknown", env: map[string]string{"HERDR_PANE_ID": "p7"}, want: ""},
		{name: "pane of a directory that is no front", env: map[string]string{"HERDR_PANE_ID": "p9"}, want: ""},
		{name: "pane of fronts/default is no front", env: map[string]string{"HERDR_PANE_ID": "p8"}, want: ""},
		{name: "drone skips pane", env: map[string]string{"HERDR_PANE_ID": "p1", "HIVE_DRONE": "d"}, want: ""},
		{name: "empty HIVE_DRONE is no drone", env: map[string]string{"HERDR_PANE_ID": "p1", "HIVE_DRONE": ""}, want: "web"},
		{name: "no fronts dir skips pane", env: map[string]string{"HERDR_PANE_ID": "p0"}, noFronts: true, want: ""},
		{name: "unknown front", args: Args{Flag: "nope", FlagSet: true}, err: "unknown front 'nope' — create it: hive front add nope"},
		{name: "unknown front for 'front'", args: Args{Flag: "nope", FlagSet: true, Command: "front"}, want: "nope", named: true},
		{name: "unknown front for 'fronts'", env: map[string]string{"HIVE_FRONT": "nope"}, args: Args{Command: "fronts"}, want: "nope", named: true},
		{name: "invalid", env: map[string]string{"HIVE_FRONT": "Web"}, err: "front 'Web' rejected: [a-z][a-z0-9_-]{0,15}, not 'default'"},
		{name: "invalid for 'front'", args: Args{Flag: "a-very-long-front-name", FlagSet: true, Command: "front"}, err: "front 'a-very-long-front-name' rejected: [a-z][a-z0-9_-]{0,15}, not 'default'"},
		{name: "completion takes anything", args: Args{Flag: "Nope", FlagSet: true, Completion: true}, want: "Nope", named: true},
		{name: "empty --front", env: map[string]string{"HIVE_FRONT": "default"}, args: Args{Flag: "", FlagSet: true}, err: "usage: hive --front <name> <command> ..."},
		{name: "empty --front on a Tab", args: Args{Flag: "", FlagSet: true, Completion: true}, want: "", named: true},
		{name: "unset env", env: map[string]string{"HIVE_FRONT": unset, "HERDR_PANE_ID": "p1"}, want: "web"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := hive(t)
			if tc.noFronts {
				os.RemoveAll(filepath.Join(d, "fronts"))
			}
			env := map[string]string{"HOME": t.TempDir(), "HIVE_DIR": d}
			for k, v := range tc.env {
				if v != unset {
					env[k] = v
				}
			}
			r, err := Resolve(load(t, env), tc.args)
			if tc.err != "" {
				var fe *ErrFront
				if !errors.As(err, &fe) || err.Error() != tc.err {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if r.Name != tc.want || r.Named != tc.named || r.PinnedElsewhere() != tc.pinnedOff {
				t.Errorf("got front %q named=%v pinnedElsewhere=%v, want %q named=%v pinnedElsewhere=%v",
					r.Name, r.Named, r.PinnedElsewhere(), tc.want, tc.named, tc.pinnedOff)
			}
			if want := (Machine{Dir: d, Fronts: filepath.Join(d, "fronts")}).FrontDir(tc.want); r.Dir != want {
				t.Errorf("Dir = %q, want %q", r.Dir, want)
			}
		})
	}
}

// Startup creates drones/ and mail/ of the resolved front, but never a named front that does not
// exist (a typo must not become a front), and never on a Tab.
func TestResolveCreates(t *testing.T) {
	d := hive(t)
	env := map[string]string{"HOME": t.TempDir(), "HIVE_DIR": d}
	cfg := load(t, env)
	exists := func(p string) bool { _, err := os.Stat(filepath.Join(d, p)); return err == nil }

	if _, err := Resolve(cfg, Args{Flag: "web", FlagSet: true, Completion: true}); err != nil {
		t.Fatal(err)
	}
	if exists("fronts/web/drones") {
		t.Error("completion created fronts/web/drones")
	}
	if _, err := Resolve(cfg, Args{Flag: "web", FlagSet: true}); err != nil {
		t.Fatal(err)
	}
	if !exists("fronts/web/drones") || !exists("fronts/web/mail") {
		t.Error("drones/ and mail/ of front web not created")
	}
	if _, err := Resolve(cfg, Args{Flag: "newf", FlagSet: true, Command: "front"}); err != nil {
		t.Fatal(err)
	}
	if exists("fronts/newf") {
		t.Error("'front' on a missing front created it")
	}
	if _, err := Resolve(cfg, Args{}); err != nil {
		t.Fatal(err)
	}
	if !exists("drones") || !exists("mail") {
		t.Error("drones/ and mail/ of the default front not created")
	}
}

func TestFrontNamesAndDroneFront(t *testing.T) {
	d := hive(t)
	m := NewMachine(load(t, map[string]string{"HOME": "/h", "HIVE_DIR": d}))
	got := m.FrontNames()
	want := []string{"default", "ops", "web"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("FrontNames = %q, want %q", got, want)
	}
	os.MkdirAll(filepath.Join(d, "fronts/ops/drones/rev"), 0o755)
	if f, ok := m.DroneFront("rev"); !ok || f != "ops" {
		t.Errorf("DroneFront(rev) = %q, %v", f, ok)
	}
	if _, ok := m.DroneFront("ghost"); ok {
		t.Error("DroneFront(ghost) found a front")
	}
}
