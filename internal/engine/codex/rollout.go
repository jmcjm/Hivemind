package codex

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"sort"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/herdr"
)

// Rollout is the file codex records thread id in, under the account's
// sessions/YYYY/MM/DD/rollout-<local time>-<id>.jsonl; ok is false when it has none.
func Rollout(accountDir, id string) (string, bool) {
	if !uuidRE.MatchString(id) {
		return "", false
	}
	m, _ := filepath.Glob(filepath.Join(accountDir, "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
	if len(m) == 0 {
		return "", false
	}
	sort.Strings(m)
	return m[len(m)-1], true
}

// DiscoverSession finds a drone's thread id: the one the SessionStart hook recorded, else the
// one herdr reports for the pane (only with herdr's codex integration installed), else the
// newest rollout in the drone's account that was started in the drone's cwd.
func (Engine) DiscoverSession(_ context.Context, p herdr.Pane, m *drone.Meta) (string, error) {
	if sid := m.Get("session_id"); sid != "" {
		return sid, nil
	}
	if p.AgentSession != nil && uuidRE.MatchString(p.AgentSession.Value) {
		return p.AgentSession.Value, nil
	}
	dir, err := Engine{}.AccountDir(homeDir(), m.Get("account"))
	if err != nil {
		return "", err
	}
	files, _ := filepath.Glob(filepath.Join(dir, "sessions", "*", "*", "*", "rollout-*.jsonl"))
	sort.Strings(files) // by date, then by local time in the name
	for i := len(files) - 1; i >= 0; i-- {
		if id, cwd := sessionMeta(files[i]); id != "" && cwd == m.Get("cwd") {
			return id, nil
		}
	}
	return "", nil
}

// sessionMeta reads the session_meta line a rollout starts with.
func sessionMeta(path string) (id, cwd string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	if !sc.Scan() {
		return "", ""
	}
	var l struct {
		Type    string `json:"type"`
		Payload struct {
			ID  string `json:"id"`
			Cwd string `json:"cwd"`
		} `json:"payload"`
	}
	if json.Unmarshal(sc.Bytes(), &l) != nil || l.Type != "session_meta" {
		return "", ""
	}
	return l.Payload.ID, l.Payload.Cwd
}
