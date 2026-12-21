// Package claude is the Claude Code engine: the only engine a drone runs today.
package claude

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
)

// Engine is Claude Code.
type Engine struct{}

func init() { engine.Register(Engine{}) }

var _ engine.Engine = Engine{}

func (Engine) Name() string      { return "claude" }
func (Engine) HerdrKind() string { return "claude" }
func (Engine) Caps() engine.Caps {
	return engine.Caps{Accounts: true, NativeHooks: true, ModelSyntax: "claude-alias"}
}

// Check has nothing to check: herdr starts claude in the drone's pane, where its PATH applies.
func (Engine) Check(context.Context) error { return nil }

// NewSessionID is a random (version 4) UUID, the form `claude --session-id` takes.
func (Engine) NewSessionID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// Efforts are the levels Claude Code's --effort takes.
var Efforts = []string{"low", "medium", "high", "xhigh", "max"}

// CheckEffort refuses a reasoning effort Claude Code would not take; what names where v came from.
// Empty is no effort at all: the flag is left out and Claude Code decides.
func CheckEffort(what, v string) error {
	if v == "" || slices.Contains(Efforts, v) {
		return nil
	}
	return fmt.Errorf("%s='%s' is not a reasoning effort — %s (empty leaves it to Claude Code)", what, v, strings.Join(Efforts, ", "))
}

// ValidateMeta accepts a drone of this engine; Claude Code takes the session ids hive recorded.
func (Engine) ValidateMeta(m *drone.Meta) error {
	if e := m.Get("engine"); e != "" && e != "claude" {
		return fmt.Errorf("drone %s runs engine '%s', not claude", m.Get("name"), e)
	}
	return nil
}

// Prepare pre-seeds folder trust for the drone's cwd in its account's .claude.json, so a fresh
// directory never raises the trust dialog (whose default button quits Claude Code). The account
// is the drone's, never the caller's CLAUDE_CONFIG_DIR: the drone's shell is started by the herdr
// server and does not inherit the caller's environment.
func (Engine) Prepare(_ context.Context, s engine.LaunchSpec) error {
	accounts.EnsureTrusted(s.Home, s.AccountDir, s.Cwd)
	return nil
}

// Launch is the claude argv and the pane environment.
//
// The system prompt goes as one line: herdr 0.8 cannot encode a multi-line agent argument for the
// target shell (invalid_agent_argument). The default account gets no CLAUDE_CONFIG_DIR at all: an
// empty value is not "the default" to Claude Code but a config dir named "". The drone's temp
// files go to its own directory on disk: CLAUDE_CODE_TMPDIR for Claude Code's own, TMPDIR for
// every tool it runs (/tmp is tmpfs, and a swarm's builds once filled RAM).
func (Engine) Launch(s engine.LaunchSpec) (engine.Launch, error) {
	argv := []string{"--dangerously-skip-permissions", "--model", s.Model}
	if s.Effort != "" {
		argv = append(argv, "--effort", s.Effort)
	}
	argv = append(argv, "--settings", filepath.Join(s.SkillDir, "drone-settings.json"))
	if len(s.DisallowedTools) > 0 {
		argv = append(argv, "--disallowedTools", strings.Join(s.DisallowedTools, ","))
	}
	argv = append(argv, "--append-system-prompt", Flatten(s.SystemPrompt))
	if s.Resume {
		argv = append(argv, "--resume", s.SessionID)
	} else {
		argv = append(argv, "--session-id", s.SessionID)
	}
	env := map[string]string{
		"HIVE_DRONE": s.Drone,
		"HIVE_DIR":   s.HiveDir,
		// Even for the default front: set, it pins the drone's every hive call to its front.
		"HIVE_FRONT": s.Front,
	}
	if s.CoordPane != "" {
		env["HIVE_COORD_PANE"] = s.CoordPane
	}
	if s.AccountDir != "" {
		env["CLAUDE_CONFIG_DIR"] = s.AccountDir
	}
	if s.TmpDir != "" {
		env["CLAUDE_CODE_TMPDIR"] = s.TmpDir
		env["TMPDIR"] = s.TmpDir
	}
	return engine.Launch{Argv: argv, Env: env}, nil
}

// Flatten is `tr '\n' ' ' | tr -s ' '`: newlines become spaces and runs of spaces one.
func Flatten(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	var b strings.Builder
	prev := false
	for _, r := range s {
		if r == ' ' {
			if prev {
				continue
			}
			prev = true
		} else {
			prev = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Dialog recognises Claude Code's dialogs by their text on the visible screen.
//
//   - trust: "Do you trust this folder?" despite --dangerously-skip-permissions. Its default
//     button is "No, exit", which quits Claude Code: move down to "Yes" before Enter.
//   - consent: the bypass-permissions consent on a machine's first use; option 2 is "Yes, I accept".
//   - resume: a long session resumed asks for a summary or a full replay; the summary is
//     preselected and far cheaper.
//   - permission: a real decision, never answered.
//
// The screen holds the transcript above the dialog too, so text of an answerable dialog (an earlier
// resume, a conversation quoting it) can stand above a permission dialog. A permission indicator
// therefore wins: an ambiguous screen is a decision, never one hive answers with Enter.
func (Engine) Dialog(screen string) engine.Dialog {
	switch {
	case strings.Contains(screen, "Do you want to proceed"), strings.Contains(screen, "requires approval"):
		return engine.Dialog{Kind: engine.Permission}
	case strings.Contains(screen, "trust this folder"):
		return engine.Dialog{Kind: engine.Trust, Keys: []string{"down", "enter"}}
	case strings.Contains(screen, "Yes, I accept"):
		return engine.Dialog{Kind: engine.Consent, Text: "2", Keys: []string{"enter"}}
	case strings.Contains(screen, "Resume from summary"):
		return engine.Dialog{Kind: engine.Resume, Keys: []string{"enter"}}
	}
	return engine.Dialog{Kind: engine.None}
}

// PromptPending is the bright text after the last ❯ (dim ghost suggestions do not count).
func (Engine) PromptPending(ansi string) string { return drone.PendingText(ansi) }

// ParseEvent reads a Claude Code hook payload. A payload that names an agent_id comes from a
// subagent and is not the drone's own turn.
func (Engine) ParseEvent(k engine.HookKind, stdin io.Reader) (engine.DroneEvent, bool, error) {
	var p struct {
		SessionID string `json:"session_id"`
		AgentID   string `json:"agent_id"`
		AgentType string `json:"agent_type"`
		Message   string `json:"message"`
	}
	data, err := io.ReadAll(stdin)
	if err != nil {
		return engine.DroneEvent{}, false, err
	}
	if len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &p); err != nil {
			return engine.DroneEvent{}, false, err
		}
	}
	ev := engine.DroneEvent{SessionID: p.SessionID, Message: p.Message, Subagent: p.AgentID != "" || p.AgentType != ""}
	switch k {
	case engine.HookTurn:
		ev.Kind = engine.TurnEnded
	case engine.HookDecision:
		ev.Kind = engine.Decision
	case engine.HookFailed:
		ev.Kind = engine.TurnFailed
	case engine.HookSessionStart:
		ev.Kind = engine.SessionStarted
	default:
		return ev, false, fmt.Errorf("unknown hook kind '%s'", k)
	}
	return ev, !ev.Subagent, nil
}
