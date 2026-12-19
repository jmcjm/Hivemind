package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/herdr"
)

var _ engine.Adopter = Engine{}

// Adopt reads what a codex started outside hive needs to come back as a drone: its account (the
// one adopt was given; codex's CODEX_HOME cannot be read off a pane), its cwd (the pane's
// foreground cwd), its thread and model. The thread is the one herdr reports for the pane (only
// with herdr's codex integration in that account), which the account must hold; without one, the
// rollout in the account last written in that cwd: the running codex writes its rollout at every
// turn. The model is the one its last
// turn ran on, so revive restarts it on the same model.
func (Engine) Adopt(_ context.Context, p herdr.Pane, account string) (*drone.Meta, error) {
	dir, err := Engine{}.AccountDir(homeDir(), account)
	if err != nil {
		return nil, err
	}
	cwd := p.ForegroundCwd
	if cwd == "" {
		cwd = p.Cwd
	}
	m := drone.NewMeta()
	m.Set("engine", "codex", "account", accountValue(account), "cwd", cwd, "session_id", "")
	path := ""
	if p.AgentSession != nil && uuidRE.MatchString(p.AgentSession.Value) {
		// herdr knows the thread (its codex integration runs in the codex's own account). An
		// account without it is the wrong account: another thread of it in the same cwd would
		// be a different conversation.
		r, ok := Rollout(dir, p.AgentSession.Value)
		if !ok {
			return nil, fmt.Errorf("thread %s is not in codex account '%s' (%s) — wrong --account?", p.AgentSession.Value, label(account), dir)
		}
		path = r
	}
	if path == "" && cwd != "" {
		path = latestRollout(dir, cwd)
	}
	if path == "" {
		return m, nil
	}
	id, _ := sessionMeta(path)
	if !uuidRE.MatchString(id) {
		return nil, fmt.Errorf("rollout %s names no thread id", path)
	}
	m.Set("session_id", id, "transcript_path", path)
	if model := lastModel(path); model != "" {
		m.Set("model", model)
	}
	return m, nil
}

// accountValue is the account as meta.json keeps it: "" for the default one.
func accountValue(a string) string {
	if a == "default" {
		return ""
	}
	return a
}

// latestRollout is the rollout of the account last written whose thread started in cwd; "" when
// there is none.
func latestRollout(accountDir, cwd string) string {
	files, _ := filepath.Glob(filepath.Join(accountDir, "sessions", "*", "*", "*", "rollout-*.jsonl"))
	best, bestT := "", int64(0)
	for _, f := range files {
		fi, err := os.Stat(f)
		if err != nil || fi.ModTime().UnixNano() < bestT {
			continue
		}
		if _, c := sessionMeta(f); c == cwd {
			best, bestT = f, fi.ModTime().UnixNano()
		}
	}
	return best
}

var turnContextTok = []byte(`"turn_context"`)

// lastModel is the model of the rollout's last turn_context line, "" when it has none.
func lastModel(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 64<<20)
	model := ""
	for sc.Scan() {
		if !bytes.Contains(sc.Bytes(), turnContextTok) {
			continue
		}
		var l struct {
			Type    string `json:"type"`
			Payload struct {
				Model string `json:"model"`
			} `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &l) == nil && l.Type == "turn_context" && l.Payload.Model != "" {
			model = l.Payload.Model
		}
	}
	return model
}
