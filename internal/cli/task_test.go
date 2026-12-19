package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func taskEnv(t *testing.T) (d, briefFile string) {
	d = swarm(t)
	briefFile = filepath.Join(t.TempDir(), "brief.md")
	t.Setenv("HIVE_NO_RULES", "1")
	return d, briefFile
}

// A task refused for a prompt a human typed into leaves the drone's current task alone: its brief
// and its report stay where they were.
func TestRefusedTaskChangesNothing(t *testing.T) {
	d, bf := taskEnv(t)
	dir := filepath.Join(d, "drones/beta")
	os.WriteFile(filepath.Join(dir, "brief.md"), []byte("old brief\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "report.md"), []byte("STATUS: DONE\n"), 0o644)
	screens := t.TempDir()
	t.Setenv("FAKE_SCREENS", screens)
	os.WriteFile(filepath.Join(screens, "w1:p5"), []byte("❯ half typed\n"), 0o644)
	os.WriteFile(bf, []byte("# New\nnew task\n"), 0o644)
	code, _, errs := run(t, "task", "beta", bf)
	if code != 1 || !strings.Contains(errs, `unsent text in its prompt: "half typed"`) {
		t.Fatalf("task over typed text: exit %d %s", code, errs)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "brief.md")); string(b) != "old brief\n" {
		t.Errorf("a refused task replaced the brief: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "report.md")); string(b) != "STATUS: DONE\n" {
		t.Errorf("a refused task moved the report away: %q", b)
	}
}

// A drone mid-turn takes one queued task: a second would replace the brief the first one reads.
func TestSecondQueuedTaskIsRefused(t *testing.T) {
	d, bf := taskEnv(t)
	t.Setenv("FAKE_AGENT_STATUS", "working")
	os.WriteFile(bf, []byte("# First\nfirst task\n"), 0o644)
	if code, out, errs := run(t, "task", "beta", bf); code != 0 || !strings.Contains(out, "task queued") {
		t.Fatalf("first task: exit %d\n%s%s", code, out, errs)
	}
	os.WriteFile(bf, []byte("# Second\nsecond task\n"), 0o644)
	code, _, errs := run(t, "task", "beta", bf)
	if code != 1 || !strings.Contains(errs, "has a task queued already") {
		t.Errorf("second queued task: exit %d %s", code, errs)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "drones/beta/brief.md")); !strings.Contains(string(b), "first task") {
		t.Errorf("the queued brief was replaced:\n%s", b)
	}
}

// A prompt herdr cannot read is not a clean one: nothing is typed into it.
func TestSayRefusesAPromptItCannotRead(t *testing.T) {
	swarm(t)
	t.Setenv("FAKE_PANE_READ_FAIL", "1")
	code, _, errs := run(t, "say", "beta", "hello")
	if code != 1 || !strings.Contains(errs, "cannot read the prompt of beta") {
		t.Errorf("say: exit %d %s", code, errs)
	}
	if len(callsOf(t, "agent", "prompt")) != 0 {
		t.Errorf("say typed into a prompt it could not read")
	}
}

// A drone told something with say has no brief, and wait still waits while it works.
func TestWaitWaitsForAWorkingDroneWithoutABrief(t *testing.T) {
	swarm(t)
	t.Setenv("FAKE_AGENT_STATUS", "working")
	code, out, errs := run(t, "wait", "beta", "--timeout", "1")
	if code != 0 || !strings.Contains(out, "wait: 1s limit reached") {
		t.Errorf("wait: exit %d\n%s%s", code, out, errs)
	}
}

// A ctx allow whose prompt cannot be delivered leaves the drone held with its handoff in place:
// the next ctx allow still finds it held and tells it to go on.
func TestCtxAllowThatCannotSayKeepsTheDroneHeld(t *testing.T) {
	d := swarm(t)
	dd := filepath.Join(d, "drones/beta")
	os.WriteFile(filepath.Join(dd, ".ctx-guard"), []byte(`{"tokens": 650000, "limit": 600000, "warned_at": 650000, "pending": true, "held": true}`), 0o644)
	os.WriteFile(filepath.Join(dd, "report.md"), []byte("STATUS: BLOCKED\n## Issues\ncontext limit\n"), 0o644)
	t.Setenv("FAKE_PANE_READ_FAIL", "1")
	if code, out, errs := run(t, "ctx", "beta", "allow", "900k"); code == 0 {
		t.Fatalf("ctx allow reported success although nothing was sent:\n%s%s", out, errs)
	}
	if _, err := os.Stat(filepath.Join(dd, "report.md")); err != nil {
		t.Errorf("the handoff report went although the drone was not told to go on: %v", err)
	}
	os.Unsetenv("FAKE_PANE_READ_FAIL")
	code, out, errs := run(t, "ctx", "beta", "allow", "900k")
	if code != 0 || strings.Contains(out, "it was not stopped at its limit") {
		t.Fatalf("second ctx allow: exit %d\n%s%s", code, out, errs)
	}
	if prompts := callsOf(t, "agent", "prompt"); len(prompts) != 1 {
		t.Errorf("prompts after the second ctx allow: %q", prompts)
	}
}
