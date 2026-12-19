package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/drone"
)

// The machine knobs that replace the fkwt patches of the bash hive (plan §1.8 b–d) and the report
// archive of kill, each proved once through the command that uses it.

func TestSpawnTakesTheDroneKnobs(t *testing.T) {
	d := swarm(t)
	os.Remove(filepath.Join(d, "accounts.conf")) // the default account, no selection
	os.MkdirAll(filepath.Join(d, "text"), 0o755)
	os.WriteFile(filepath.Join(d, "text/drone.system_prompt.md"), []byte("Never spawn subagents.\nDo it yourself.\n"), 0o644)
	os.WriteFile(filepath.Join(d, "hive.conf"), []byte("HIVE_DRONE_DISALLOWED_TOOLS=Agent,Task,PushNotification\n"), 0o644)
	code, out, errs := run(t, "spawn", "delta")
	if code != 0 {
		t.Fatalf("spawn: exit %d\n%s%s", code, out, errs)
	}
	log, _ := os.ReadFile(os.Getenv("FAKE_HERDR_LOG"))
	for _, want := range []string{
		"--disallowedTools Agent,Task,PushNotification --append-system-prompt",
		"nobody watches your panel. Never spawn subagents. Do it yourself. --session-id ",
	} {
		if !strings.Contains(string(log), want) {
			t.Errorf("herdr log lacks %q:\n%s", want, log)
		}
	}
}

func TestTaskTakesTheBriefKnobs(t *testing.T) {
	d := swarm(t)
	os.MkdirAll(filepath.Join(d, "rules"), 0o755)
	os.WriteFile(filepath.Join(d, "rules/granice-wspolne.md"), []byte("- WSPOLNE\n"), 0o644)
	os.WriteFile(filepath.Join(d, "rules/granice-wms.md"), []byte("- WMS\n"), 0o644)
	os.MkdirAll(filepath.Join(d, "text"), 0o755)
	os.WriteFile(filepath.Join(d, "text/brief.footer.md"), []byte("Machine gate: release it.\n"), 0o644)
	os.WriteFile(filepath.Join(d, "hive.conf"), []byte(
		"HIVE_RULES_KEYWORDS=Granice:Granice (bezwzględne),Rules:Boundaries (absolute)\n"+
			"HIVE_RULES_FILE_PREFIXES=granice-,\nHIVE_RULES_COMMON=granice-wspolne,common\n"), 0o644)
	os.WriteFile(filepath.Join(d, "brief.md"), []byte("# Zadanie\nGranice: wms\n\nRobota.\n"), 0o644)
	t.Setenv("FAKE_AGENT_STATUS", "working") // a drone mid-turn: the task is queued, no polling
	code, out, errs := run(t, "task", "beta", filepath.Join(d, "brief.md"))
	if code != 0 || !strings.Contains(out, "task: boundaries for beta from granice-wspolne.md granice-wms.md") {
		t.Fatalf("task: exit %d\n%s%s", code, out, errs)
	}
	b, _ := os.ReadFile(filepath.Join(d, "drones/beta/brief.md"))
	for _, want := range []string{"## Granice (bezwzględne)\n\n- WSPOLNE\n\n- WMS\n", "describe what you need.\n\nMachine gate: release it.\n"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("brief lacks %q:\n%s", want, b)
		}
	}
	os.WriteFile(filepath.Join(d, "brief.md"), []byte("# Zadanie\nRobota.\n"), 0o644)
	_, _, errs = run(t, "task", "beta", filepath.Join(d, "brief.md"))
	if want := "add a line 'Granice: <blocks>' (blocks in " + filepath.Join(d, "rules") + ": wms wspolne ) or a '## Granice' section"; !strings.Contains(errs, want) {
		t.Errorf("refusal %q lacks %q", errs, want)
	}
}

func TestKillKeepsTheReport(t *testing.T) {
	d := swarm(t)
	os.WriteFile(filepath.Join(d, "drones/beta/report.md"), []byte("STATUS: DONE\n"), 0o644)
	os.WriteFile(filepath.Join(d, "hive.conf"), []byte("HIVE_REPORT_ARCHIVE={hive}/shared/reports/{drone}/report.md\n"), 0o644)
	code, out, errs := run(t, "kill", "beta")
	kept := filepath.Join(d, "shared/reports/beta/report.md")
	if code != 0 || !strings.Contains(out, "kill: report of beta kept as "+kept) {
		t.Fatalf("kill: exit %d\n%s%s", code, out, errs)
	}
	if b, _ := os.ReadFile(kept); string(b) != "STATUS: DONE\n" {
		t.Errorf("archived report: %q", b)
	}
}

// A drone name is one path component: '..' names the front's directory, and removing it would
// take the whole HIVE_DIR (bash's rm refused '.' and '..'; Go's RemoveAll does not).
func TestKillDotDotLeavesHiveDirIntact(t *testing.T) {
	d := swarm(t)
	run(t, "kill", "..", "--purge")
	if _, err := os.Stat(filepath.Join(d, "drones/beta")); err != nil {
		t.Fatalf("kill .. --purge removed HIVE_DIR: %v", err)
	}
}

// With ClickUp tracking configured, a brief no gate tied to a task leaves the drone with no task:
// the previous task's id goes, so the turn-end sync cannot report this task to it.
func TestTaskClearsThePreviousClickUpTask(t *testing.T) {
	d := swarm(t)
	os.MkdirAll(filepath.Join(d, "clickup"), 0o755)
	os.WriteFile(filepath.Join(d, "clickup/config"), []byte("token=x\n"), 0o600)
	meta := filepath.Join(d, "drones/beta/meta.json")
	os.WriteFile(meta, []byte(`{"name": "beta", "pane_id": "w1:p5", "clickup_task": "86abc123", "modules": "wms", "impact": "api"}`), 0o644)
	os.WriteFile(filepath.Join(d, "brief.md"), []byte("# Next\n## Boundaries\n- none\n"), 0o644)
	t.Setenv("FAKE_AGENT_STATUS", "working")
	code, out, errs := run(t, "task", "beta", filepath.Join(d, "brief.md"))
	if code != 0 || !strings.Contains(errs, "no plugin gate tied this brief to a task") {
		t.Fatalf("task: exit %d\n%s%s", code, out, errs)
	}
	m, _ := drone.LoadMeta(meta)
	for _, k := range []string{"clickup_task", "modules", "impact"} {
		if !m.Has(k) || m.Get(k) != "" {
			t.Errorf("%s after an untracked brief: %s", k, m.JQ())
		}
	}
}
