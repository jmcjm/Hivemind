package hive

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// Session is what hc-hive knows about one agent it started: the coordinator's
// HIVE_DIR/coord.json, a drone's drones/<name>/meta.json.
type Session struct {
	Name string `json:"name"`
	Role string `json:"role"`
	// Terminal is the core's address, t7. Empty in coord.json while coord-start replaces the
	// coordinator's terminal: one that got no further is finished by the next.
	Terminal string `json:"terminal"`
	CoreID   string `json:"core_id"`
	// Machine and MachineID are where a drone on another machine runs (task --on): what this core
	// calls the machine, the first part of Terminal, and its core's id, which stays when the name
	// changes. Cwd, Argv, Prompt and Account are that machine's. Terminal is empty while nobody
	// knows whether the drone started.
	Machine   string `json:"machine,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
	// SessionID is the id of the agent's session, made by task: Claude Code's --session-id, the
	// key of a later --resume; for opencode the id its plugin creates the session with. codex makes
	// its own: empty until its first prompt.
	SessionID string `json:"session_id"`
	// Argv is the command line without the brief prompt: what a resume starts again, with the
	// session flags replaced (ResumeArgv).
	Argv []string `json:"argv"`
	// Prompt is the first prompt, the drone's brief pointer: sent again only by a resume that
	// finds no transcript, because then it never arrived.
	Prompt string `json:"prompt,omitempty"`
	Cwd    string `json:"cwd"`
	// Engine is the agent a drone runs on; "" is claude. Model is recorded for the engines whose
	// launcher builds the command line anew on every start.
	Engine string `json:"engine,omitempty"`
	Model  string `json:"model,omitempty"`
	// Settings are the hive settings the drone was started with (its deny list, its rules), as its
	// task found them in the environment or hive.conf: every later start, in whatever environment,
	// takes them from here.
	Settings map[string]string `json:"settings,omitempty"`
	// PromptID is the message id an engine's plugin submits Prompt with, so that a repeat is no
	// second brief; Briefed is set once the engine has taken it.
	PromptID string `json:"prompt_id,omitempty"`
	Briefed  bool   `json:"briefed,omitzero"`
	// Account is the Claude account a drone runs on, as shown ("default" for ~/.claude).
	Account string `json:"account,omitempty"`
	// ConfigDir is the CLAUDE_CONFIG_DIR a coordinator runs with, "" for the default account; nil
	// in a record from before it was kept.
	ConfigDir *string `json:"config_dir,omitzero"`
	Started   string  `json:"started"`
	Task      string  `json:"task,omitempty"`
	// Extra are the keys plugins wrote (a brief gate's clickup_task, modules …): kept on every
	// rewrite.
	Extra map[string]jsontext.Value `json:",embed"`
}

// waitsForBrief reports whether s's engine is not on record as having taken its brief: one that is
// handed it by a plugin, or codex, whose thread begins with it. A Claude Code drone never is,
// whatever a plugin once left in its record.
func (s *Session) waitsForBrief() bool {
	switch s.engineName() {
	case EngineClaude:
		return false
	case EngineCodex:
		return s.SessionID == ""
	}
	return s.PromptID != "" && !s.Briefed
}

func (e *Env) coordPath() string { return filepath.Join(e.Front.Dir, "coord.json") }

func (e *Env) metaPath(name string) string { return filepath.Join(e.Front.DroneDir(name), "meta.json") }

func readSession(path string) (*Session, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Session
	if err := json.Unmarshal(dropForeign(b), &s); err != nil {
		return nil, err
	}
	// Left by versions whose rewrite dropped the plugins' keys; the next rewrite is without it.
	if string(s.Extra["Extra"]) == "{}" {
		delete(s.Extra, "Extra")
	}
	return &s, nil
}

// dropForeign takes out of a record the keys that became hc-hive's own after plugins could have
// written them, where the value is not hc-hive's: it must not make the whole record unreadable.
func dropForeign(b []byte) []byte {
	var m map[string]jsontext.Value
	if json.Unmarshal(b, &m) != nil {
		return b
	}
	foreign := false
	for k, own := range map[string]any{"settings": new(map[string]string), "prompt_id": new(string), "briefed": new(bool),
		"machine": new(string), "machine_id": new(string)} {
		if v, ok := m[k]; ok && json.Unmarshal(v, own) != nil {
			delete(m, k)
			foreign = true
		}
	}
	if !foreign {
		return b
	}
	out, err := json.Marshal(m)
	if err != nil {
		return b
	}
	return out
}

func writeSession(path string, s *Session) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return tmpfile.Write(path, filepath.Base(path)+".", append(b, '\n'), 0o644)
}

// record writes drone s's meta.json when a start or a revive has given it a new terminal.
func (e *Env) record(s *Session) error {
	unlock, err := e.lockMeta(s.Name)
	if err != nil {
		return err
	}
	defer unlock()
	return writeSession(e.metaPath(s.Name), s)
}

// update changes drone name's record on behalf of its terminal. An event of a terminal that has
// been replaced since is refused: the record is the replacement's.
func (e *Env) update(name, terminal string, change func(*Session)) error {
	unlock, err := e.lockMeta(name)
	if err != nil {
		return err
	}
	defer unlock()
	s, err := readSession(e.metaPath(name))
	if err != nil {
		return err
	}
	if terminal == "" || s.Terminal != terminal {
		return Die("drone %s runs in %s, not in %q", name, s.Terminal, terminal)
	}
	change(s)
	return writeSession(e.metaPath(name), s)
}

// lockMeta takes the lock every read-modify-write of a drone's meta.json holds (drone.SetMeta).
func (e *Env) lockMeta(name string) (func(), error) {
	return lock.Flock(filepath.Join(e.Front.DroneDir(name), drone.MetaLock), 10*time.Second)
}

// drone reads a drone's meta.json; nil and no error when there is no such drone.
func (e *Env) drone(name string) (*Session, error) {
	s, err := readSession(e.metaPath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return s, err
}

// droneNames are the drones of the front: directories under drones/ with a meta.json.
func (e *Env) droneNames() []string {
	entries, _ := os.ReadDir(e.Front.Drones)
	var out []string
	for _, d := range entries {
		if d.IsDir() {
			if _, err := os.Stat(e.metaPath(d.Name())); err == nil {
				out = append(out, d.Name())
			}
		}
	}
	return out
}
