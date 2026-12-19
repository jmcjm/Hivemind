package cli

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/drone"
)

// A codex drone's context through the hive commands: read off its rollout, the soft context guard
// holding the drone at its limit, hive ctx and ctx allow.

// codexRolloutAt records thread codexSID, started in cwd, in an account, followed by the turn
// lines of tests/go-fixtures/codex/rollout-tail.jsonl (codex 0.179; its last token count with info
// set is 12389 input + 3504 output, which /status showed as "15.9K used").
func codexRolloutAt(t *testing.T, accountDir, cwd string) string {
	t.Helper()
	tail, err := os.ReadFile("../../tests/go-fixtures/codex/rollout-tail.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	day := filepath.Join(accountDir, "sessions/2026/12/19")
	os.MkdirAll(day, 0o755)
	p := filepath.Join(day, "rollout-2026-12-19T01-26-34-"+codexSID+".jsonl")
	head := `{"timestamp":"2026-12-19T12:22:08.128Z","ordinal":0,"type":"session_meta","payload":{"account_scoped":true,"session_id":"` +
		codexSID + `","id":"` + codexSID + `","cwd":"` + cwd + `"}}` + "\n"
	if err := os.WriteFile(p, append([]byte(head), tail...), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCodexContextGuard(t *testing.T) {
	d := swarm(t)
	fakeCodex(t, false)
	home := os.Getenv("HOME")
	tr := codexRolloutAt(t, filepath.Join(home, ".codex"), "/home/u/repo")
	dd := filepath.Join(d, "drones/kappa")
	os.MkdirAll(dd, 0o755)
	os.WriteFile(filepath.Join(dd, "meta.json"), []byte(`{"name":"kappa","pane_id":"w1:p7","engine":"codex","session_id":"`+
		codexSID+`","transcript_path":"`+tr+`","ctx_limit":"10000"}`), 0o644)
	os.WriteFile(filepath.Join(dd, "brief.md"), []byte("# Brief: kappa\n"), 0o644)
	stop := func(active string) string {
		return `{"session_id":"` + codexSID + `","turn_id":"01a28e40-28ae-7c93-93b9-5ba65bc39f92","transcript_path":"` + tr +
			`","cwd":"/home/u/repo","hook_event_name":"Stop","model":"gpt-6.3-astra","permission_mode":"bypassPermissions","stop_hook_active":` +
			active + `,"last_assistant_message":"ok"}`
	}
	turn := func(active string) string {
		t.Helper()
		t.Setenv("HIVE_DRONE", "kappa")
		defer os.Unsetenv("HIVE_DRONE")
		code, out, errs := runIn(t, stop(active), "hook", "drone-event", "turn", "--engine", "codex")
		if code != 0 || errs != "" {
			t.Fatalf("turn: exit %d, stderr %q", code, errs)
		}
		return out
	}

	// Over the limit for the first time: the turn is held with codex's block decision, and no
	// letter goes out for that stop.
	out := turn("false")
	var hold struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(out), &hold); err != nil || hold.Decision != "block" ||
		!strings.HasPrefix(hold.Reason, "Context limit 10k: this session's context is ~15k.") ||
		!strings.Contains(hold.Reason, filepath.Join(dd, "report.md")+" with STATUS: BLOCKED") {
		t.Fatalf("held turn: stdout %q (%v)", out, err)
	}
	if l := eventLetters(t, d); len(l) != 0 {
		t.Fatalf("a held turn sent %v", l)
	}
	if b, _ := os.ReadFile(filepath.Join(dd, ".context")); !strings.HasPrefix(string(b), `{"tokens":15893,`) {
		t.Errorf(".context: %q", b)
	}

	// The drone writes its handoff and ends the continued turn: reported, never held again.
	os.WriteFile(filepath.Join(dd, "report.md"), []byte("STATUS: BLOCKED\n## Issues\ncontext limit 10k (context ~15k)\n"), 0o644)
	if out := turn("true"); out != "" {
		t.Fatalf("continued turn: stdout %q", out)
	}
	if l := eventLetters(t, d); len(l) != 1 || l[0]["subject"] != "context limit 10k (context ~15k): handoff (report: BLOCKED)" {
		t.Fatalf("handoff letter: %v", l)
	}

	// hive ctx reads the rollout; ctx allow archives the handoff and tells the drone to go on.
	if code, out, errs := run(t, "ctx", "kappa"); code != 0 || out != "ctx: kappa — context ~15k at its last turn end, limit 10k, warned at 10k\n" {
		t.Fatalf("ctx: exit %d\n%s%s", code, out, errs)
	}
	code, out, errs := run(t, "ctx", "kappa", "allow")
	if code != 0 || !strings.Contains(out, "ctx: kappa — limit 300k") {
		t.Fatalf("ctx allow: exit %d\n%s%s", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(dd, "report.md")); !os.IsNotExist(err) {
		t.Errorf("the handoff report was not archived: %v", err)
	}
	prompts := callsOf(t, "agent", "prompt")
	if len(prompts) != 1 || !slices.ContainsFunc(prompts[0], func(a string) bool {
		return strings.HasPrefix(a, "Context limit: the coordinator lets you go on (new limit: 300k).")
	}) {
		t.Errorf("ctx allow prompts: %q", prompts)
	}

	// Under the new limit the next turn end is an ordinary one.
	if out := turn("false"); out != "" {
		t.Fatalf("turn under the new limit: stdout %q", out)
	}
	if l := eventLetters(t, d); len(l) != 2 || !slices.ContainsFunc(l, func(m map[string]string) bool {
		return m["subject"] == "finished a turn (report: no report)"
	}) {
		t.Errorf("letters after allow: %v", l)
	}

	// A drone that reported its task before it reached the limit is not held: the letter names
	// the limit next to the report's status.
	os.Remove(filepath.Join(dd, ".ctx-guard"))
	drone.SetMeta(filepath.Join(dd, "meta.json"), "ctx_limit", "12000")
	os.WriteFile(filepath.Join(dd, "report.md"), []byte("STATUS: DONE\n"), 0o644)
	if out := turn("false"); out != "" {
		t.Fatalf("reported drone was held: %q", out)
	}
	if l := eventLetters(t, d); !slices.ContainsFunc(l, func(m map[string]string) bool {
		return m["subject"] == "finished a turn (report: DONE), context limit 12k (context ~15k)"
	}) {
		t.Errorf("letters of a reported drone: %v", l)
	}
}
