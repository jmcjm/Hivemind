package paths

import (
	"fmt"
	"os"

	"github.com/jmcjm/Hivemind/internal/config"
)

// Args is what front resolution needs from the command line.
type Args struct {
	// Flag is the value of --front; FlagSet tells an empty --front "" from no flag.
	Flag    string
	FlagSet bool
	// Command is the subcommand. "front" and "fronts" manage the fronts themselves and work
	// with a named front that does not exist.
	Command string
	// Completion resolves for a Tab: nothing is validated and nothing is created.
	Completion bool
}

// Resolved is the front a command acts on, and how it was found.
type Resolved struct {
	Front
	Machine Machine
	// Named: the front was named by --front or HIVE_FRONT, not found through the calling pane.
	Named bool
	// Flag: named by --front on this command line.
	Flag bool
	// Inherited is the HIVE_FRONT this process inherited; InheritedSet is false when none was.
	Inherited    string
	InheritedSet bool
}

// PinnedElsewhere reports whether the process inherited a HIVE_FRONT (coord-start pins its
// session that way) naming a front other than the resolved one.
func (r Resolved) PinnedElsewhere() bool {
	return r.InheritedSet && Label(r.Inherited) != r.Label()
}

// ErrFront is returned for a front name that is rejected or does not exist. Its text is the
// message the bash version died with.
type ErrFront struct{ Msg string }

func (e *ErrFront) Error() string { return e.Msg }

// Resolve decides which front a command acts on:
//
//  1. --front <name>;
//  2. else HIVE_FRONT from the environment (set, even empty, counts as named);
//  3. else, when the process is not a drone (HIVE_DRONE unset or empty) and HIVE_DIR/fronts
//     exists, the front whose coord.pane holds $HERDR_PANE_ID;
//  4. else the default front.
//
// An empty --front is a usage error, as in bash: a script whose $F came out empty must not act
// on the default front. "default" names the default front. A named front must be a valid name
// and, except for the front/fronts commands, exist as HIVE_DIR/fronts/<name>/. Outside completion, the resolved
// front's drones/ and mail/ are created when the front exists (the default one always does), as
// the bash version did at startup. The caller exports HIVE_FRONT=Name for child processes.
func Resolve(cfg *config.Config, a Args) (Resolved, error) {
	m := NewMachine(cfg)
	r := Resolved{Machine: m}
	r.Inherited, r.InheritedSet = cfg.Env("HIVE_FRONT")

	var name string
	if a.FlagSet && a.Flag == "" && !a.Completion {
		return r, &ErrFront{"usage: hive --front <name> <command> ..."}
	}
	switch {
	case a.FlagSet:
		name, r.Named, r.Flag = a.Flag, true, true
	case r.InheritedSet:
		name, r.Named = r.Inherited, true
	default:
		if drone, _ := cfg.Env("HIVE_DRONE"); drone == "" && isDir(m.Fronts) {
			pane, _ := cfg.Env("HERDR_PANE_ID")
			name, _ = m.FrontOfPane(pane)
		}
	}
	name = Normalize(name)
	r.Front = m.Front(name)
	if a.Completion {
		return r, nil
	}
	if name != "" {
		if !ValidFront(name) {
			return r, &ErrFront{fmt.Sprintf("front '%s' rejected: [a-z][a-z0-9_-]{0,15}, not 'default'", name)}
		}
		if a.Command != "front" && a.Command != "fronts" && !isDir(r.Dir) {
			return r, &ErrFront{fmt.Sprintf("unknown front '%s' — create it: hive front add %s", name, name)}
		}
	}
	// Never for a named front that does not exist: that is how a typo would become a front.
	if name == "" || isDir(r.Dir) {
		for _, d := range []string{r.Drones, r.Mail} {
			if err := os.MkdirAll(d, 0o777); err != nil {
				return r, err
			}
		}
	}
	return r, nil
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
