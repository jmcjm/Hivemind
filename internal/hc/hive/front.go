package hive

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// A front is an independent swarm with a coordinator of its own: a directory (HIVE_DIR for the
// default front, HIVE_DIR/fronts/<name> for a named one) and the label
// hive.front on every terminal it starts. Every terminal gets HIVE_FRONT, so its hooks, inbox and
// send act on its own front; a resume keeps it (restart_env).

// UseFront makes the command act on a front: the --front flag when given, else HIVE_FRONT, else
// the default front. A named front has to exist unless create is set (coord-start makes it), so
// a typo never becomes a front of its own.
func (e *Env) UseFront(flag string, flagSet, create bool) error {
	name := flag
	if !flagSet {
		name = e.Getenv("HIVE_FRONT")
	} else if flag == "" {
		return &ExitError{Code: 2, Msg: "usage: hc-hive --front <name> <command> ..."}
	}
	name = paths.Normalize(name)
	if name != "" && !paths.ValidFront(name) {
		return Die("front '%s' rejected: [a-z][a-z0-9_-]{0,15}, not 'default'", name)
	}
	f := e.Machine.Front(name)
	if name != "" && !isDir(f.Dir) {
		if !create {
			return Die("unknown front '%s' — its coordinator makes it: hc-hive --front %s coord-start", name, name)
		}
		if err := os.MkdirAll(f.Dir, 0o777); err != nil {
			return Die("cannot create front %s: %v", name, err)
		}
	}
	e.Front = f
	return nil
}

// coordName is the front's coordinator terminal name: names are unique among the core's live
// terminals, so each front's coordinator has its own.
func (e *Env) coordName() string {
	if e.Front.Name == "" {
		return CoordName
	}
	return CoordName + "-" + e.Front.Name
}

// coordHome is the directory the front's coordinator runs in.
func (e *Env) coordHome() string {
	if e.Front.Name == "" {
		return e.Machine.CoordHome
	}
	return filepath.Join(e.Machine.CoordHome, e.Front.Name)
}

// space is the id of the Herdr app space the front's coordinator is placed in, its drones under it.
func (e *Env) space() string { return "hive-" + e.Front.Label() }

// nameSpace calls the front's space after the front in the app, which would call it after the
// coordinator's directory. The app knows the space only a moment after its first terminal started.
// Without the app, or with its window closed, the space keeps the directory's name.
func (e *Env) nameSpace() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		out, err := exec.CommandContext(ctx, "herdr-app", "do", "space.rename", "--id", e.space(), "--name", e.Front.Label()).CombinedOutput()
		if err == nil || !strings.Contains(string(out), "no space") {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// droneFront is the front a drone of that name lives in; drone names are unique across fronts,
// because they are also terminal names in one core.
func (e *Env) droneFront(name string) (paths.Front, bool) {
	if !paths.Component(name) {
		return paths.Front{}, false
	}
	for _, fn := range e.Machine.FrontNames() {
		f := e.Machine.Front(fn)
		if _, err := os.Stat(filepath.Join(f.DroneDir(name), "meta.json")); err == nil {
			return f, true
		}
	}
	return paths.Front{}, false
}

// reservedName reports a name a drone may not take.
func reservedName(name string) bool { return nameProblem(name) != "" }

// nameProblem says why a drone may not take name, or "" when it may. A drone's name is also its
// terminal name, so hc's own name rule (herdr-core addr::check_name) applies on top of hc-hive's.
func nameProblem(name string) string {
	switch {
	case !drone.ValidName(name):
		return "use 1-32 of a-z 0-9 - _, starting with a letter"
	case drone.Reserved(name):
		return "coord, all and lock are hc-hive's own"
	case name == CoordName || strings.HasPrefix(name, CoordName+"-"):
		return "it is a coordinator's terminal name"
	case idShaped(name):
		return "hc refuses names shaped like its terminal ids (t, a digit 1-9, then only digits and the consonants bcdfghjkmnpqrstvwxyz, as t1 or t2b)"
	}
	return ""
}

// idShaped mirrors herdr-core's terminals::id_shaped.
func idShaped(name string) bool {
	rest, ok := strings.CutPrefix(name, "t")
	if !ok || rest == "" || rest[0] < '1' || rest[0] > '9' {
		return false
	}
	return strings.Trim(rest, "0123456789bcdfghjkmnpqrstvwxyz") == ""
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
