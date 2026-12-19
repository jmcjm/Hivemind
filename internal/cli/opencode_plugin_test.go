package cli

import (
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine/opencode"
)

// The hive-drone plugin end to end: the installed plugin, driven by a scripted opencode event
// stream (tests/opencode-plugin/harness.mjs), calls the real hive binary's `hook drone-event`,
// which mails the coordinator. The event shapes are opencode 2.5.1's, as captured live.

// goEnv is the go tool's module and build caches as the machine has them, read before a test
// moves HOME: a build under a test's HOME would fill a module cache nobody can delete.
var goEnv = func() []string {
	out, err := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "env", "GOMODCACHE", "GOCACHE").Output()
	f := strings.Fields(string(out))
	if err != nil || len(f) != 2 {
		return nil
	}
	return []string{"GOMODCACHE=" + f[0], "GOCACHE=" + f[1]}
}()

// pluginRun installs the plugin into the swarm, runs the harness over the script and returns the
// harness's summary line. HIVE_BIN is a hive built from this tree.
func pluginRun(t *testing.T, d, droneName string, script []any) map[string]any {
	t.Helper()
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH: the plugin harness needs it")
	}
	// The harness needs module.registerHooks and TypeScript type stripping (node 23.6+, 22.15+
	// with flags): an older node skips instead of failing.
	probe := `const m = require("node:module"); process.exit(typeof m.registerHooks === "function" && process.features.typescript ? 0 : 3)`
	if exec.Command(nodeBin, "-e", probe).Run() != nil {
		t.Skip("this node lacks module.registerHooks or TypeScript stripping: the plugin harness needs both")
	}
	if _, err := opencode.InstallPlugin(d); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "hive")
	gobin := filepath.Join(runtime.GOROOT(), "bin", "go")
	build := exec.Command(gobin, "build", "-o", bin, "../../cmd/hive")
	build.Env = append(os.Environ(), goEnv...)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building hive: %s\n%s", err, out)
	}
	sf := filepath.Join(t.TempDir(), "script.json")
	b, _ := json.Marshal(script)
	os.WriteFile(sf, b, 0o644)
	harness, _ := filepath.Abs("../../tests/opencode-plugin/harness.mjs")
	cmd := exec.Command(nodeBin, harness, filepath.Join(d, opencode.PluginDir, "index.ts"), sf)
	cmd.Env = append(os.Environ(), "HIVE_DRONE="+droneName, "HIVE_FRONT=default", "HIVE_BIN="+bin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("harness: %s\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var sum map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &sum); err != nil {
		t.Fatalf("harness output %q: %s", out, err)
	}
	return sum
}

// lettersAfter waits until n letters are in the coordinator's mailbox (the plugin does not wait
// for hive), then a little longer for any extra one, and returns them.
func lettersAfter(t *testing.T, d string, n int) []map[string]string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for len(eventLetters(t, d)) < n && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(700 * time.Millisecond)
	return eventLetters(t, d)
}

func ev(typ string, data map[string]any) map[string]any {
	return map[string]any{"type": typ, "data": data}
}

func TestOpencodePluginMailsTheCoordinator(t *testing.T) {
	const root, child = "ses_root", "ses_child"
	tokens := map[string]any{"input": 1000, "output": 3, "reasoning": 0, "cache": map[string]any{"read": 200, "write": 50}}
	childTokens := map[string]any{"input": 9000, "output": 3, "reasoning": 0, "cache": map[string]any{"read": 0, "write": 0}}
	script := []any{
		[]any{
			// A turn of the drone: one letter, and the context of its last step recorded.
			ev("session.execution.started", map[string]any{"sessionID": root}),
			ev("session.step.ended", map[string]any{"sessionID": root, "tokens": tokens}),
			ev("session.execution.succeeded", map[string]any{"sessionID": root}),
			// A subagent in the background: the root's execution ends while the child runs, and
			// resumes with its result. Only the resumed root's end is the drone's turn end.
			ev("session.execution.started", map[string]any{"sessionID": root}),
			ev("session.created", map[string]any{"sessionID": child, "parentID": root}),
			ev("session.execution.started", map[string]any{"sessionID": child}),
			ev("session.execution.succeeded", map[string]any{"sessionID": root}),
			// The subagent asks for a permission: a decision whoever raised it.
			ev("permission.asked", map[string]any{"id": "per_1", "sessionID": child, "action": "shell", "resources": []string{"echo askme"}}),
			ev("session.step.ended", map[string]any{"sessionID": child, "tokens": childTokens}),
			ev("session.execution.failed", map[string]any{"sessionID": child, "error": map[string]any{"type": "ProviderError", "message": "subagent failure"}}),
			ev("session.execution.started", map[string]any{"sessionID": root}),
			ev("session.execution.succeeded", map[string]any{"sessionID": root}),
			// The question tool's form.
			ev("form.created", map[string]any{"form": map[string]any{"id": "frm_1", "sessionID": root, "title": "Questions",
				"fields": []any{map[string]any{"key": "q0", "title": "Branch", "description": "Which branch should I use?", "type": "string"}}}}),
			// A failed turn is loud; an interrupted one sends nothing.
			ev("session.execution.failed", map[string]any{"sessionID": root, "error": map[string]any{"type": "ProviderError", "message": "Rate limit (429) exceeded\nretry later"}}),
			ev("session.execution.interrupted", map[string]any{"sessionID": root, "reason": "user"}),
			map[string]any{"throw": "stream broke"},
		},
		// The stream is subscribed again after a broken one, and mail goes on.
		[]any{ev("session.execution.succeeded", map[string]any{"sessionID": root})},
	}

	t.Run("letters", func(t *testing.T) {
		d := swarm(t)
		dd := filepath.Join(d, "drones/oc1")
		os.MkdirAll(dd, 0o755)
		os.WriteFile(filepath.Join(dd, "meta.json"), []byte(`{"name":"oc1","engine":"opencode"}`), 0o644)
		sum := pluginRun(t, d, "oc1", script)
		if sum["subscribes"] != float64(2) || sum["gapMs"].(float64) < 900 {
			t.Errorf("subscriptions %v: want 2, about 1 s apart", sum)
		}
		var got []string
		for _, l := range lettersAfter(t, d, 6) {
			if l["from"] != "oc1" {
				t.Errorf("letter from %q", l["from"])
			}
			got = append(got, l["kind"]+" | "+l["subject"]+" | "+l["body"])
		}
		slices.Sort(got)
		want := []string{
			"decision | needs a decision | Questions\nBranch: Which branch should I use?",
			"decision | needs a decision | shell echo askme",
			"done | finished a turn (report: no report) | ",
			"done | finished a turn (report: no report) | ",
			"done | finished a turn (report: no report) | ",
			"done | turn failed: Rate limit 429 exceeded retry later | Rate limit (429) exceeded retry later",
		}
		if !slices.Equal(got, want) {
			t.Errorf("letters:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if c, _ := os.ReadFile(filepath.Join(dd, opencode.ContextFile)); !strings.HasPrefix(string(c), `{"tokens":1250,"at":`) {
			t.Errorf(".context %q, want 1250 tokens (input + cache read + cache write)", c)
		}
		// opencode made the session; the plugin reported the root's id and revive resumes it.
		if m, _ := drone.LoadMeta(filepath.Join(dd, "meta.json")); m == nil || m.Get("session_id") != root {
			t.Errorf("meta.json does not record the root session %s: %v", root, m)
		}
	})

	t.Run("muted", func(t *testing.T) {
		d := swarm(t)
		dd := filepath.Join(d, "drones/oc1")
		os.MkdirAll(dd, 0o755)
		os.WriteFile(filepath.Join(dd, "meta.json"), []byte(`{"name":"oc1","engine":"opencode"}`), 0o644)
		os.WriteFile(filepath.Join(dd, ".mute"), nil, 0o644)
		pluginRun(t, d, "oc1", script[:1])
		if l := lettersAfter(t, d, 0); len(l) != 0 {
			t.Errorf("a muted drone mailed: %v", l)
		}
		if c, _ := os.ReadFile(filepath.Join(dd, opencode.ContextFile)); !strings.HasPrefix(string(c), `{"tokens":1250,`) {
			t.Errorf(".context %q: a muted drone's context is still recorded", c)
		}
	})

	// The stream breaks while a subagent runs, and the child's end is lost in the gap: the turn
	// ends after the gap still mail. A session first seen after the gap is a child created in it;
	// a root interrupt ends the hold on its background children.
	t.Run("a reconnect while a subagent runs", func(t *testing.T) {
		d := swarm(t)
		dd := filepath.Join(d, "drones/oc1")
		os.MkdirAll(dd, 0o755)
		os.WriteFile(filepath.Join(dd, "meta.json"), []byte(`{"name":"oc1","engine":"opencode"}`), 0o644)
		const gapChild, child2 = "ses_gapchild", "ses_child2"
		pluginRun(t, d, "oc1", []any{
			[]any{
				ev("session.execution.started", map[string]any{"sessionID": root}),
				ev("session.created", map[string]any{"sessionID": child, "parentID": root}),
				ev("session.execution.started", map[string]any{"sessionID": child}),
				ev("session.execution.succeeded", map[string]any{"sessionID": root}),
				map[string]any{"throw": "stream broke"},
			},
			[]any{
				ev("session.execution.started", map[string]any{"sessionID": root}),
				ev("session.execution.succeeded", map[string]any{"sessionID": root}),
				ev("session.execution.started", map[string]any{"sessionID": gapChild}),
				ev("session.execution.failed", map[string]any{"sessionID": gapChild, "error": map[string]any{"message": "child failure"}}),
				ev("session.execution.succeeded", map[string]any{"sessionID": gapChild}),
				ev("session.created", map[string]any{"sessionID": child2, "parentID": root}),
				ev("session.execution.started", map[string]any{"sessionID": child2}),
				ev("session.execution.interrupted", map[string]any{"sessionID": root, "reason": "user"}),
				ev("session.execution.started", map[string]any{"sessionID": root}),
				ev("session.execution.succeeded", map[string]any{"sessionID": root}),
			},
		})
		var got []string
		for _, l := range lettersAfter(t, d, 2) {
			got = append(got, l["subject"])
		}
		if want := []string{"finished a turn (report: no report)", "finished a turn (report: no report)"}; !slices.Equal(got, want) {
			t.Errorf("letters %q, want %q", got, want)
		}
	})
}
