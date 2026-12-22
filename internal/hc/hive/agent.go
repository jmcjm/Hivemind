package hive

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/lock"
)

// agent is one session of the swarm as a launcher and the hooks find it: a drone, or the front's
// coordinator.
type agent struct {
	name  string // what others call it: "coord" for the coordinator
	coord bool
	// dir holds the agent's own files: its prompt, a launcher's sockets and log.
	dir string
	// record is its Session: meta.json, coord.json for the coordinator.
	record  string
	mailbox string
}

func (e *Env) agentNamed(name string) agent {
	a := agent{name: name, dir: e.Front.DroneDir(name), record: e.metaPath(name), mailbox: e.Front.Mailbox(name)}
	if name == "coord" {
		a.coord, a.dir, a.record = true, e.Front.Dir, e.coordPath()
	}
	return a
}

// self is the agent this process belongs to.
func (e *Env) self() agent { return e.agentNamed(e.me()) }

// prompt is what the swarm adds to the agent's instructions. The coordinator's is the one its
// coord-start wrote, as for Claude Code: a style card that has grown too large since must not keep
// it from coming back. In an outpost it is the one the coordinator's side had a part in.
func (a agent) prompt(e *Env) string {
	if a.coord {
		return strings.TrimRight(string(mustRead(e.coordPromptPath())), "\n")
	}
	if e.inOutpost() {
		return strings.TrimRight(string(mustRead(e.dronePromptPath(a.name))), "\n")
	}
	return e.dronePrompt(a.name)
}

func (e *Env) coordPromptPath() string { return filepath.Join(e.Front.Dir, "coord-prompt.md") }

// lock takes the lock every read-modify-write of the agent's record holds (drone.SetMeta).
func (a agent) lock() (func(), error) {
	return lock.Flock(filepath.Join(filepath.Dir(a.record), drone.MetaLock), 10*time.Second)
}

// write replaces the agent's record.
func (a agent) write(s *Session) error {
	unlock, err := a.lock()
	if err != nil {
		return err
	}
	defer unlock()
	return writeSession(a.record, s)
}

// change rewrites the agent's record as edit leaves it, unless edit refuses.
func (a agent) change(edit func(*Session) error) error {
	unlock, err := a.lock()
	if err != nil {
		return err
	}
	defer unlock()
	s, err := readSession(a.record)
	if err != nil {
		return err
	}
	if err := edit(s); err != nil {
		return err
	}
	return writeSession(a.record, s)
}

// update is change on behalf of the agent's terminal. An event of a terminal that has been replaced
// since is refused: the record is the replacement's.
func (a agent) update(terminal string, edit func(*Session)) error {
	return a.change(func(s *Session) error {
		if terminal == "" || s.Terminal != terminal {
			return Die("%s runs in %s, not in %q", a.name, s.Terminal, terminal)
		}
		edit(s)
		return nil
	})
}

// recorded is the agent's record once it names terminal: the start or revive that made the terminal
// writes it a moment after the terminal runs.
func (a agent) recorded(terminal string) (*Session, error) {
	for until := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if s, err := readSession(a.record); err == nil && terminal != "" && s.Terminal == terminal {
			return s, nil
		}
		if time.Now().After(until) {
			return nil, Die("%s: %s is not recorded in terminal %q", launcherCmd, a.name, terminal)
		}
	}
}

// coordEngine is what differs between the agents a coordinator runs on. The way it is started,
// recognised, replaced and recorded (CoordStart) and what its hooks say are the same for all.
type coordEngine interface {
	title() string
	// coordCheck refuses a coord-start before anything changes.
	coordCheck(e *Env, o *LaunchOptions) error
	// coordResume reports whether the conversation of old, the lost coordinator whose terminal was t,
	// can go on, and then fills in s and o with what it ran with.
	coordResume(e *Env, s, old *Session, t core.Terminal, o *LaunchOptions) bool
	// coordStart prepares the files of coordinator s, whose prompt is in promptFile, and returns its
	// terminal's command and environment. It fills in the rest of s.
	coordStart(e *Env, s *Session, o LaunchOptions, promptFile string) (launch, error)
	// transcript reads the size of a coordinator's context from its transcript, for the context guard
	// (hooks.Env.Context); nil for Claude Code's, which the guard reads itself.
	transcript(e *Env) func(path string) (tokens, warn int64, ok bool)
	// ownerRules are the files with the owner's instructions the coordinator s follows.
	ownerRules(e *Env, s *Session) []string
}

// CoordEngines are the values coord-start's --engine takes.
var CoordEngines = []string{EngineClaude, EngineCodex, EngineOpencode}

func coordEngineNamed(name string) (coordEngine, error) {
	if eng, err := engineNamed(name); err == nil {
		if c, ok := eng.(coordEngine); ok {
			return c, nil
		}
	}
	return nil, Die("coord-start: unknown engine %q — a coordinator runs on %s", name, strings.Join(CoordEngines, ", "))
}

// coordinator is the front's coordinator on record and its engine; without a record that can be
// read, an empty one on Claude Code.
func (e *Env) coordinator() (*Session, coordEngine) {
	if s, err := readSession(e.coordPath()); err == nil {
		if eng, err := coordEngineNamed(s.Engine); err == nil {
			return s, eng
		}
	}
	return &Session{}, claudeEngine{}
}
