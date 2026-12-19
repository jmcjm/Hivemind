// Package opencode is the opencode engine: a drone that runs `opencode --standalone --auto` in its
// pane, with its configuration, rules and permissions handed over per drone through the
// environment, never through the user's opencode config.
package opencode

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
)

// Engine is opencode.
type Engine struct{}

func init() { engine.Register(Engine{}) }

var _ engine.Engine = Engine{}

func (Engine) Name() string      { return "opencode" }
func (Engine) HerdrKind() string { return "opencode" }

// Caps: no hive accounts (credentials live in opencode's own store), signals through a plugin, and
// models named <providerID>/<modelID>.
func (Engine) Caps() engine.Caps {
	return engine.Caps{Accounts: false, NativeHooks: false, ModelSyntax: "provider/model"}
}

// MinVersion is the oldest opencode the engine was verified on: --standalone, --auto and
// --session that creates a missing session under the given id.
var MinVersion = [3]int{2, 5, 0}

var versionRE = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// Check needs opencode on PATH in a version that has the flags the launch uses, and the hive-drone
// plugin installed in the version this hive ships: without the plugin a drone runs but never
// mails the coordinator.
func (Engine) Check(ctx context.Context) error {
	if err := checkVersion(ctx); err != nil {
		return err
	}
	return checkPlugin(hiveDir())
}

// hiveDir is HIVE_DIR as the hive config reads it: the environment's value, or $HOME/.herdr-hive.
func hiveDir() string {
	if d := os.Getenv("HIVE_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".herdr-hive")
}

func checkVersion(ctx context.Context) error {
	bin, err := exec.LookPath("opencode")
	if err != nil {
		return errors.New("opencode is not on PATH — an opencode drone cannot start")
	}
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return fmt.Errorf("opencode --version failed (%s) — cannot tell whether it can run a drone", err)
	}
	m := versionRE.FindStringSubmatch(string(out))
	if m == nil {
		return fmt.Errorf("opencode --version printed no version: %q", strings.TrimSpace(string(out)))
	}
	var v [3]int
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	for i := range v {
		if v[i] != MinVersion[i] {
			if v[i] < MinVersion[i] {
				return fmt.Errorf("opencode %s is too old for a drone — %d.%d.%d or newer is needed", m[0], MinVersion[0], MinVersion[1], MinVersion[2])
			}
			break
		}
	}
	return nil
}

// NewSessionID is ses_ and 32 lowercase hex digits. opencode refuses a session id that does not
// start with "ses", and --session creates a missing session under exactly the id given.
func (Engine) NewSessionID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "ses_" + hex.EncodeToString(b[:]), nil
}

// sessionRE is the shape of opencode's session ids: hive's ses_<hex> and opencode's own
// (ses_d749cbda4ffek4cAv0F5Qh08bv).
var sessionRE = regexp.MustCompile(`^ses[A-Za-z0-9_]+$`)

// modelRE is <providerID>/<modelID>, split at the first '/': the model id may hold more of them
// (openrouter/anthropic/claude-x) and a #variant.
var modelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[^\s/][^\s]*$`)

// ValidModel reports whether m is a model opencode can be given: <providerID>/<modelID>.
func ValidModel(m string) bool { return modelRE.MatchString(m) }

// ValidateMeta checks what revive and move resume an opencode drone from: the engine, a session
// id opencode accepts, and the model.
func (Engine) ValidateMeta(m *drone.Meta) error {
	name := m.Get("name")
	if e := m.Get("engine"); e != "opencode" {
		if e == "" {
			e = "claude"
		}
		return fmt.Errorf("drone %s runs engine '%s', not opencode", name, e)
	}
	if sid := m.Get("session_id"); !sessionRE.MatchString(sid) {
		return fmt.Errorf("drone %s has session id '%s' — opencode takes only ids starting with 'ses'", name, sid)
	}
	// hive has no default model: one the user's opencode would pick could be any provider's.
	switch mod := m.Get("model"); {
	case mod == "":
		return fmt.Errorf("drone %s has no model — an opencode drone needs --model <provider>/<model> (or HIVE_OPENCODE_MODEL)", name)
	case !ValidModel(mod):
		return fmt.Errorf("drone %s has model '%s' — opencode takes <provider>/<model>", name, mod)
	}
	return nil
}

// Dialog: opencode raises no trust, consent or resume dialog on a fresh HOME, a new session or a
// resumed one, and under --auto no permission dialog either. The question tool is denied to
// drones (see Launch), so nothing on its screen is a dialog hive answers.
func (Engine) Dialog(string) engine.Dialog { return engine.Dialog{Kind: engine.None} }

// PromptPending does not read opencode's input box yet: every screen counts as clean.
// TODO(WP-O3): the ┃/╹ input-box reader over herdr's ANSI captures.
func (Engine) PromptPending(string) string { return "" }

// ParseEvent reads the payload the hive-drone plugin sends with each signal:
// {"message":…, "session_id":…, "subagent":bool, "tokens":{input, output, reasoning,
// cache:{read, write}}}. The tokens are the usage of the session's last model step; the context
// they stand for is input + cache.read + cache.write, the claude guard's formula. A subagent's
// turn end or failure is not the drone's own and is ignored; a decision is forwarded whoever
// raised it, since a real one must never be silenced.
func (Engine) ParseEvent(k engine.HookKind, stdin io.Reader) (engine.DroneEvent, bool, error) {
	var p struct {
		Message   string `json:"message"`
		SessionID string `json:"session_id"`
		Subagent  bool   `json:"subagent"`
		Tokens    struct {
			Input int `json:"input"`
			Cache struct {
				Read  int `json:"read"`
				Write int `json:"write"`
			} `json:"cache"`
		} `json:"tokens"`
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
	ev := engine.DroneEvent{Message: p.Message, SessionID: p.SessionID, Subagent: p.Subagent,
		Tokens: p.Tokens.Input + p.Tokens.Cache.Read + p.Tokens.Cache.Write}
	switch k {
	case engine.HookTurn:
		ev.Kind = engine.TurnEnded
	case engine.HookDecision:
		ev.Kind = engine.Decision
		return ev, true, nil
	case engine.HookFailed:
		ev.Kind = engine.TurnFailed
	case engine.HookSessionStart:
		ev.Kind = engine.SessionStarted
	default:
		return ev, false, fmt.Errorf("unknown hook kind '%s'", k)
	}
	return ev, !ev.Subagent, nil
}
