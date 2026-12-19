package herdr

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These tests run the fake herdr of the bash suites (tests/fake-herdr/herdr), which logs every
// call's argv: the Go client must send the argv the bash version sends.

func fake(t *testing.T) (Exec, func() []string) {
	t.Helper()
	bin, err := filepath.Abs("../../tests/fake-herdr/herdr")
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "herdr.log")
	t.Setenv("FAKE_HERDR_LOG", log)
	return Exec{Bin: bin}, func() []string {
		b, _ := os.ReadFile(log)
		return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	}
}

func TestExecCalls(t *testing.T) {
	x, logged := fake(t)
	ctx := context.Background()
	t.Setenv("FAKE_AGENT_STATUS", "working")
	t.Setenv("FAKE_SESSION_ID", "sid-1")
	t.Setenv("FAKE_WORKSPACE_PANES", "2")
	t.Setenv("FAKE_DEAD_PANES", "w5:p1")

	if !x.Reachable(ctx) {
		t.Fatal("Reachable = false")
	}
	p, err := x.PaneGet(ctx, "w1:p2")
	if err != nil {
		t.Fatal(err)
	}
	if want := (Pane{PaneID: "w1:p2", WorkspaceID: "w1", TabID: "w1:t2", Agent: "claude", AgentStatus: "working",
		AgentSession: &AgentSession{Kind: "id", Value: "sid-1"}}); p.PaneID != want.PaneID || p.WorkspaceID != want.WorkspaceID ||
		p.TabID != want.TabID || p.Agent != want.Agent || p.AgentStatus != want.AgentStatus || *p.AgentSession != *want.AgentSession {
		t.Errorf("PaneGet = %+v", p)
	}
	if st := Status(ctx, x, "w5:p1"); st != "dead" {
		t.Errorf("Status of a gone pane = %q, want dead", st)
	}
	if cur, err := x.PaneCurrent(ctx); err != nil || cur != "w1:p1" {
		t.Errorf("PaneCurrent = %q, %v", cur, err)
	}
	if c, err := x.TabCreate(ctx, "w1", CreateOpts{Label: "d", Cwd: "/tmp", Env: []string{"HIVE_DRONE=d", "A=b c"}}); err != nil ||
		c != (Created{WorkspaceID: "w1", TabID: "w1:t9", PaneID: "w1:p9"}) {
		t.Errorf("TabCreate = %+v, %v", c, err)
	}
	if c, err := x.WorkspaceCreate(ctx, CreateOpts{Label: "d", Cwd: "/tmp"}); err != nil || c != (Created{WorkspaceID: "w9", PaneID: "w9:p1"}) {
		t.Errorf("WorkspaceCreate = %+v, %v", c, err)
	}
	if w, err := x.WorkspaceGet(ctx, "w1"); err != nil || w != (Workspace{WorkspaceID: "w1", PaneCount: 2, TabCount: 1}) {
		t.Errorf("WorkspaceGet = %+v, %v", w, err)
	}
	if tb, err := x.TabGet(ctx, "w1:t2"); err != nil || tb != (Tab{TabID: "w1:t2", PaneCount: 1}) {
		t.Errorf("TabGet = %+v, %v", tb, err)
	}
	if shown, err := x.NotificationShow(ctx, "title", "body", "request"); err != nil || !shown {
		t.Errorf("NotificationShow = %v, %v", shown, err)
	}
	if s, err := x.PaneRead(ctx, "w1:p2", ReadOpts{Lines: 60, ANSI: true}); err != nil || s != "" {
		t.Errorf("PaneRead = %q, %v", s, err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Error(err)
		}
	}
	_, err = x.PaneRead(ctx, "w1:p2", ReadOpts{Lines: 30})
	must(err)
	must(x.PaneSendKeys(ctx, "w1:p2", "ctrl+u"))
	must(x.PaneSendText(ctx, "w1:p2", "2"))
	must(x.PaneClose(ctx, "w1:p2"))
	must(x.TabClose(ctx, "w1:t2"))
	must(x.TabRename(ctx, "w1:t2", "new"))
	must(x.WorkspaceClose(ctx, "w9"))
	must(x.WorkspaceRename(ctx, "w9", "new"))
	must(x.AgentStart(ctx, "d", "claude", "w1:p9", 60*time.Second, []string{"--model", "opus", "--append-system-prompt", "a b"}))
	must(x.AgentPrompt(ctx, "d", "Read it -- now"))
	must(x.AgentSendKeys(ctx, "d", "down"))
	must(x.AgentWait(ctx, "d", []string{"idle", "done"}, 5*time.Second))
	must(x.AgentRename(ctx, "w1:p9", "d2"))

	want := []string{
		"workspace list",
		"pane get w1:p2",
		"pane get w5:p1",
		"pane current --current",
		"tab create --workspace w1 --label d --cwd /tmp --no-focus --env HIVE_DRONE=d --env A=b c",
		"workspace create --label d --cwd /tmp --no-focus",
		"workspace get w1",
		"tab get w1:t2",
		"notification show title --body body --sound request",
		"pane read w1:p2 --source visible --lines 60 --format ansi",
		"pane read w1:p2 --source visible --lines 30",
		"pane send-keys w1:p2 ctrl+u",
		"pane send-text w1:p2 2",
		"pane close w1:p2",
		"tab close w1:t2",
		"tab rename w1:t2 new",
		"workspace close w9",
		"workspace rename w9 new",
		"agent start d --kind claude --pane w1:p9 --timeout 60000 -- --model opus --append-system-prompt a b",
		"agent prompt d Read it -- now",
		"agent send-keys d down",
		"agent wait d --until idle --until done --timeout 5000",
		"agent rename w1:p9 d2",
	}
	got := logged()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("herdr argv:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestExecFailures(t *testing.T) {
	x, _ := fake(t)
	ctx := context.Background()

	t.Setenv("FAKE_AGENT_START_BUSY", "1")
	err := x.AgentStart(ctx, "d", "claude", "p", time.Minute, nil)
	if !HasCode(err, "agent_pane_busy") {
		t.Errorf("first start: err = %v, want agent_pane_busy", err)
	}
	if err := x.AgentStart(ctx, "d", "claude", "p", time.Minute, nil); err != nil {
		t.Errorf("second start: %v", err)
	}
	t.Setenv("FAKE_AGENT_START_BUSY", "0")
	t.Setenv("FAKE_AGENT_START_FAIL", "1")
	if err := x.AgentStart(ctx, "d", "claude", "p", time.Minute, nil); !HasCode(err, "spawn_failed") || HasCode(err, "agent_not_ready") {
		t.Errorf("failed start: err = %v, want spawn_failed only", err)
	}

	t.Setenv("FAKE_TOAST_SHOWN", "0")
	if shown, err := x.NotificationShow(ctx, "t", "b", "request"); err != nil || shown {
		t.Errorf("NotificationShow with no client = %v, %v", shown, err)
	}

	t.Setenv("FAKE_DEAD_PANES", "gone")
	if st := Status(ctx, x, "gone"); st != "dead" {
		t.Errorf("Status of a pane herdr does not have = %q, want dead", st)
	}

	t.Setenv("FAKE_HERDR_DOWN", "1")
	if x.Reachable(ctx) {
		t.Error("Reachable with the server down")
	}
	if _, err := x.PaneGet(ctx, "p"); !HasCode(err, "server_not_running") {
		t.Errorf("PaneGet with the server down: err = %v", err)
	}
	// A server that does not answer says nothing about the pane.
	if st := Status(ctx, x, "p"); st != "unknown" {
		t.Errorf("Status with the server down = %q, want unknown", st)
	}

	if (Exec{Bin: filepath.Join(t.TempDir(), "no-herdr")}).Reachable(ctx) {
		t.Error("Reachable without a herdr binary")
	}
}

// A reply without a "pane" member is the pane itself, as the bash pane_status read it.
func TestPaneGetUnwrapped(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "herdr")
	script := "#!/bin/sh\necho '{\"result\":{\"pane_id\":\"p1\",\"agent_status\":\"blocked\"}}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if st := Status(context.Background(), Exec{Bin: bin}, "p1"); st != "blocked" {
		t.Errorf("Status = %q, want blocked", st)
	}
}
