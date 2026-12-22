package hive

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// Session is what hc-hive knows about one Claude Code it started: the coordinator's
// HIVE_DIR/coord.json, a drone's drones/<name>/meta.json.
type Session struct {
	Name string `json:"name"`
	Role string `json:"role"`
	// Terminal is the core's address, t7. Empty in coord.json while coord-start replaces the
	// coordinator's terminal: one that got no further is finished by the next.
	Terminal string `json:"terminal"`
	CoreID   string `json:"core_id"`
	// SessionID is Claude Code's session id (--session-id), the key of a later --resume.
	SessionID string `json:"session_id"`
	// Argv is the command line without the brief prompt: what a resume starts again, with the
	// session flags replaced (ResumeArgv).
	Argv []string `json:"argv"`
	// Prompt is the first prompt, the drone's brief pointer: sent again only by a resume that
	// finds no transcript, because then it never arrived.
	Prompt string `json:"prompt,omitempty"`
	Cwd    string `json:"cwd"`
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

func (e *Env) coordPath() string { return filepath.Join(e.Front.Dir, "coord.json") }

func (e *Env) metaPath(name string) string { return filepath.Join(e.Front.DroneDir(name), "meta.json") }

func readSession(path string) (*Session, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Session
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	// Left by versions whose rewrite dropped the plugins' keys; the next rewrite is without it.
	if string(s.Extra["Extra"]) == "{}" {
		delete(s.Extra, "Extra")
	}
	return &s, nil
}

func writeSession(path string, s *Session) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return tmpfile.Write(path, filepath.Base(path)+".", append(b, '\n'), 0o644)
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
