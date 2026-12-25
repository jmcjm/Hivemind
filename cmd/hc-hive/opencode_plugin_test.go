package main

import (
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/engine/opencode"
)

// The hive-drone plugin end to end: the installed plugin, driven by a scripted opencode event stream
// (testdata/plugin-harness.mjs of internal/engine/opencode), calls hc-hive's `hook drone-event`, which mails
// the coordinator. The event shapes are opencode 2.5.1's, as captured live.

// pluginRun installs the plugin for a drone oc1, runs the harness over the script and returns the drone's
// HIVE_DIR and the harness's summary line.
func pluginRun(t *testing.T, script []any) (dir string, summary map[string]any) {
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
	d := t.TempDir()
	if _, err := opencode.InstallPlugin(d); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(d, "drones", "oc1"), 0o755)
	os.WriteFile(filepath.Join(d, "drones", "oc1", "meta.json"), []byte(`{"name":"oc1","engine":"opencode","terminal":"t9"}`), 0o644)
	sf := filepath.Join(t.TempDir(), "script.json")
	b, _ := json.Marshal(script)
	os.WriteFile(sf, b, 0o644)
	harness, _ := filepath.Abs("../../internal/engine/opencode/testdata/plugin-harness.mjs")
	self, _ := filepath.Abs(os.Args[0])
	cmd := exec.Command(nodeBin, harness, filepath.Join(d, opencode.PluginDir, "index.ts"), sf)
	cmd.Env = []string{"HC_HIVE_TEST_MAIN=1", "HOME=" + d, "PATH=/usr/bin:/bin", "HC_SOCKET=" + filepath.Join(d, "no-core.sock"),
		"HIVE_DIR=" + d, "HIVE_DRONE=oc1", "HIVE_FRONT=default", "HC_HIVE_ROLE=drone", "HC_TERMINAL_ID=t9", "HIVE_BIN=" + self}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("harness: %s\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &summary); err != nil {
		t.Fatalf("harness output %q: %s", out, err)
	}
	return d, summary
}

// lettersAfter waits until n letters are in the coordinator's mailbox (the plugin does not wait for hc-hive),
// then a little longer for any extra one, and returns them as "kind | subject | body", sorted.
func lettersAfter(t *testing.T, d string, n int) (out []string) {
	t.Helper()
	list := func() []string {
		files, _ := filepath.Glob(filepath.Join(d, "mail", "coord", "*.json"))
		return files
	}
	for until := time.Now().Add(15 * time.Second); len(list()) < n && time.Now().Before(until); {
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(700 * time.Millisecond)
	for _, f := range list() {
		var l struct{ From, Kind, Subject, Body string }
		b, _ := os.ReadFile(f)
		if err := json.Unmarshal(b, &l, json.MatchCaseInsensitiveNames(true)); err != nil || l.From != "oc1" {
			t.Errorf("letter %s: %v", b, err)
		}
		out = append(out, l.Kind+" | "+l.Subject+" | "+l.Body)
	}
	slices.Sort(out)
	return out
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
		d, sum := pluginRun(t, script)
		if sum["subscribes"] != float64(2) || sum["gapMs"].(float64) < 900 {
			t.Errorf("subscriptions %v: want 2, about 1 s apart", sum)
		}
		got, want := lettersAfter(t, d, 6), []string{
			"decision | needs a decision: Questions Branch: Which branch should I use? | Questions\nBranch: Which branch should I use?",
			"decision | needs a decision: shell echo askme | shell echo askme",
			"done | turn ended (report: no report) | ",
			"done | turn ended (report: no report) | ",
			"done | turn ended (report: no report) | ",
			"done | turn failed (no report) | Rate limit (429) exceeded\nretry later",
		}
		if !slices.Equal(got, want) {
			t.Errorf("letters:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	})

	// The stream breaks while a subagent runs, and the child's end is lost in the gap: the turn
	// ends after the gap still mail. A session first seen after the gap is a child created in it;
	// a root interrupt ends the hold on its background children.
	t.Run("a reconnect while a subagent runs", func(t *testing.T) {
		const gapChild, child2 = "ses_gapchild", "ses_child2"
		d, _ := pluginRun(t, []any{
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
		got, want := lettersAfter(t, d, 2), []string{"done | turn ended (report: no report) | ", "done | turn ended (report: no report) | "}
		if !slices.Equal(got, want) {
			t.Errorf("letters %q, want %q", got, want)
		}
	})
}
