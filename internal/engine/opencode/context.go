package opencode

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
)

// ContextFile is the drone's last known context size, {"tokens":N,"at":<unix seconds>}, written by
// `hive hook drone-event` from the tokens the hive-drone plugin passes with each turn end.
const ContextFile = ".context"

// exportTimeout bounds the fallback: `session export --standalone` starts a server of its own.
var exportTimeout = 30 * time.Second

// ContextTokens is the size of the drone's context: what its last turn end recorded in
// <drone dir>/.context, or, when nothing was recorded yet, the last assistant message of
// `opencode session export <session> --standalone` (seconds, not for hot paths). The meta must
// come from LoadMeta, which knows the drone's directory.
func (Engine) ContextTokens(ctx context.Context, m *drone.Meta) (int, error) {
	if m.Path() != "" {
		data, err := os.ReadFile(filepath.Join(filepath.Dir(m.Path()), ContextFile))
		if err == nil {
			var c struct {
				Tokens int `json:"tokens"`
			}
			if err := json.Unmarshal(bytes.TrimSpace(data), &c); err == nil && c.Tokens > 0 {
				return c.Tokens, nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return 0, err
		}
	}
	sid := m.Get("session_id")
	if !sessionRE.MatchString(sid) {
		return 0, fmt.Errorf("drone %s has no opencode session to read", m.Get("name"))
	}
	ctx, cancel := context.WithTimeout(ctx, exportTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "opencode", "session", "export", sid, "--standalone").Output()
	if err != nil {
		return 0, fmt.Errorf("opencode session export %s: %v", sid, err)
	}
	return exportTokens(out)
}

// exportTokens reads a session export: the context of its last assistant message that carries
// token usage, input + cache.read + cache.write.
func exportTokens(data []byte) (int, error) {
	var x struct {
		Messages []struct {
			Type   string `json:"type"`
			Tokens *struct {
				Input int `json:"input"`
				Cache struct {
					Read  int `json:"read"`
					Write int `json:"write"`
				} `json:"cache"`
			} `json:"tokens"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(data, &x); err != nil {
		return 0, fmt.Errorf("session export unreadable: %v", err)
	}
	for i := len(x.Messages) - 1; i >= 0; i-- {
		if msg := x.Messages[i]; msg.Type == "assistant" && msg.Tokens != nil {
			return msg.Tokens.Input + msg.Tokens.Cache.Read + msg.Tokens.Cache.Write, nil
		}
	}
	return 0, nil
}

var _ engine.ContextReader = Engine{}
