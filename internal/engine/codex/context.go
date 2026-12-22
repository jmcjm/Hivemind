package codex

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
)

var (
	_ engine.ContextReader = Engine{}
	_ engine.TurnHolder    = Engine{}
)

// ContextTokens is the size of the drone's context, read from its rollout: the one meta.json
// names (transcript_path, recorded by the SessionStart hook), else the rollout of its thread in
// its account.
func (Engine) ContextTokens(_ context.Context, m *drone.Meta) (int, error) {
	path := m.Get("transcript_path")
	if fi, err := os.Stat(path); path == "" || err != nil || !fi.Mode().IsRegular() {
		dir, err := Engine{}.AccountDir(homeDir(), m.Get("account"))
		if err != nil {
			return 0, err
		}
		p, ok := Rollout(dir, m.Get("session_id"))
		if !ok {
			return 0, fmt.Errorf("drone %s has no codex rollout to read", m.Get("name"))
		}
		path = p
	}
	n, ok := RolloutContext(path)
	if !ok {
		return 0, fmt.Errorf("rollout %s holds no token count", path)
	}
	return n, nil
}

// RolloutContext is the context size of a codex thread: the last token_count event of its
// rollout, last_token_usage.input_tokens + output_tokens. That is the figure /status shows as
// "used" (checked against codex 0.179: 12.4K and 15.9K used for 12359 and 15893). Input counts
// the cached input already, so cached_input_tokens is not added. The tail is read first (4 MiB,
// then 32 MiB, then the whole file), as for Claude Code's transcripts. ok is false when the
// rollout holds no token count; the format is codex's own and not a stable interface, so a line
// that does not read is skipped.
func RolloutContext(path string) (int, bool) {
	n, _, ok := RolloutUsage(path)
	return n, ok
}

// RolloutUsage is RolloutContext with the size of the model's context window as the same event
// names it, 0 when it does not.
func RolloutUsage(path string) (tokens, window int, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, 0, false
	}
	size := fi.Size()
	for _, chunk := range []int64{4 << 20, 32 << 20, size} {
		start := max(size-chunk, 0)
		data := make([]byte, size-start)
		if _, err := f.ReadAt(data, start); err != nil && err != io.EOF {
			return 0, 0, false
		}
		lines := bytes.Split(data, []byte{'\n'})
		for i := len(lines) - 1; i >= 0; i-- {
			if n, window, ok := tokenCount(lines[i]); ok {
				return n, window, true
			}
		}
		if start == 0 {
			break
		}
	}
	return 0, 0, false
}

var tokenCountTok = []byte(`"token_count"`)

// tokenCount reads one rollout line: an event_msg token_count whose info is set (codex writes
// info null before the first model call of a thread).
func tokenCount(line []byte) (tokens, window int, ok bool) {
	if !bytes.Contains(line, tokenCountTok) {
		return 0, 0, false
	}
	var l struct {
		Type    string `json:"type"`
		Payload struct {
			Type string `json:"type"`
			Info *struct {
				Last struct {
					Input  int `json:"input_tokens"`
					Output int `json:"output_tokens"`
				} `json:"last_token_usage"`
				Window int `json:"model_context_window"`
			} `json:"info"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &l) != nil || l.Type != "event_msg" || l.Payload.Type != "token_count" || l.Payload.Info == nil {
		return 0, 0, false
	}
	n := l.Payload.Info.Last.Input + l.Payload.Info.Last.Output
	return n, l.Payload.Info.Window, n > 0
}

// HoldTurn is a Stop hook's block decision: codex continues the turn with reason as the model's
// next instruction, and the Stop that ends that continuation carries stop_hook_active (verified
// with codex 0.179, in exec and in the TUI).
func (Engine) HoldTurn(reason string) string {
	b, _ := json.Marshal(struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}{"block", reason})
	return string(b)
}
