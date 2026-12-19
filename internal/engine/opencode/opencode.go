// Package opencode is the opencode engine: a drone that runs `opencode --standalone --auto` in its
// pane, with its configuration, rules and permissions handed over per drone through the
// environment, never through the user's opencode config.
package opencode

import (
	"context"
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
	"github.com/jmcjm/Hivemind/internal/herdr"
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
	return engine.Caps{Accounts: false, NativeHooks: false, ModelSyntax: "provider/model", ResumeNeedsSession: true}
}

// MinVersion is the oldest opencode a drone runs on: the version the engine, its plugin and its
// screen reader were verified live on. --standalone, --auto and a --session that creates a
// missing session under the given id are older; the plugin's event shapes (session.step.ended
// tokens, form.created, permission.asked) are 2.5.1's.
var MinVersion = [3]int{2, 5, 1}

// LatestVerified is the newest minor line verified live. A newer opencode still runs a drone,
// with a warning: its events or its input box may have changed under the plugin and the typing
// guard.
var LatestVerified = [2]int{2, 5}

var versionRE = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// Check needs opencode on PATH in a version that has the flags the launch uses, and the hive-drone
// plugin installed in the version this hive ships: without the plugin a drone runs but never
// mails the coordinator.
func (Engine) Check(ctx context.Context) error {
	v, text, err := version(ctx)
	if err != nil {
		return err
	}
	if cmp(v, MinVersion) < 0 {
		return fmt.Errorf("opencode %s is too old for a drone — %d.%d.%d or newer is needed", text, MinVersion[0], MinVersion[1], MinVersion[2])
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

// version is `opencode --version` as numbers and as printed.
func version(ctx context.Context) (v [3]int, text string, err error) {
	bin, err := exec.LookPath("opencode")
	if err != nil {
		return v, "", errors.New("opencode is not on PATH — an opencode drone cannot start")
	}
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return v, "", fmt.Errorf("opencode --version failed (%s) — cannot tell whether it can run a drone", err)
	}
	m := versionRE.FindStringSubmatch(string(out))
	if m == nil {
		return v, "", fmt.Errorf("opencode --version printed no version: %q", strings.TrimSpace(string(out)))
	}
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, m[0], nil
}

// cmp orders two versions like strings.Compare.
func cmp(a, b [3]int) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// newerWarning is the warning for an opencode past LatestVerified; "" when it is not, or when its
// version cannot be read (Check has refused that already).
func newerWarning(ctx context.Context) string {
	v, text, err := version(ctx)
	if err != nil || cmp(v, [3]int{LatestVerified[0], LatestVerified[1], 1 << 30}) <= 0 {
		return ""
	}
	return fmt.Sprintf("opencode %s is newer than the %d.%d line hive was verified on — if the drone sends no letters or hive says it to a half-typed prompt, its events or input box changed", text, LatestVerified[0], LatestVerified[1])
}

// NewSessionID is "": opencode makes the session at the drone's first prompt, and the hive-drone
// plugin reports its id (session-start), which the core records in meta.json. hive does not make
// opencode's ids itself: their format is opencode's own business (it encodes the creation time,
// and its free models refuse a session whose id does not).
func (Engine) NewSessionID() (string, error) { return "", nil }

// DiscoverSession is the session id of a drone whose plugin has not recorded it: the one herdr's
// opencode integration reports for the pane. opencode's session list is not asked: it holds
// every session of the machine's opencode, and nothing in it tells the drone's from another in
// the same directory.
func (Engine) DiscoverSession(_ context.Context, p herdr.Pane, m *drone.Meta) (string, error) {
	if sid := m.Get("session_id"); sid != "" {
		return sid, nil
	}
	if p.AgentSession != nil && sessionRE.MatchString(p.AgentSession.Value) {
		return p.AgentSession.Value, nil
	}
	return "", nil
}

// sessionRE is the shape of opencode's session ids: opencode's own (ses_d749cbda4ffek4cAv0F5Qh08bv)
// and the ses_<32 hex> earlier hives made.
var sessionRE = regexp.MustCompile(`^ses[A-Za-z0-9_]+$`)

// modelRE is <providerID>/<modelID>, split at the first '/': the model id may hold more of them
// (openrouter/anthropic/claude-x) and a #variant.
var modelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[^\s/][^\s]*$`)

// ValidModel reports whether m is a model opencode can be given: <providerID>/<modelID>.
func ValidModel(m string) bool { return modelRE.MatchString(m) }

// ValidateMeta checks what an opencode drone is started or resumed from: the engine, a session id
// opencode accepts (or none), and the model.
func (Engine) ValidateMeta(m *drone.Meta) error {
	name := m.Get("name")
	if e := m.Get("engine"); e != "opencode" {
		if e == "" {
			e = "claude"
		}
		return fmt.Errorf("drone %s runs engine '%s', not opencode", name, e)
	}
	// No session is a drone opencode has not made one for yet: spawn starts it so, and revive and
	// move refuse it (Caps.ResumeNeedsSession).
	if sid := m.Get("session_id"); sid != "" && !sessionRE.MatchString(sid) {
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
