package cli

import (
	"context"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
)

// stub is an engine the lifecycle commands know nothing about: whatever spawn, revive, kill and
// prune do with it they must take from the interface.
type stub struct{}

func init() { engine.Register(stub{}) }

func (stub) Name() string                                     { return "stub" }
func (stub) HerdrKind() string                                { return "stubkind" }
func (stub) Caps() engine.Caps                                { return engine.Caps{ModelSyntax: "any"} }
func (stub) Check(context.Context) error                      { return nil }
func (stub) NewSessionID() (string, error)                    { return "stub-session", nil }
func (stub) ValidateMeta(*drone.Meta) error                   { return nil }
func (stub) Dialog(string) engine.Dialog                      { return engine.Dialog{} }
func (stub) PromptPending(string) string                      { return "" }
func (stub) Prepare(context.Context, engine.LaunchSpec) error { return nil }

// ParseEvent reads {"tokens":N} as the end of a turn.
func (stub) ParseEvent(_ engine.HookKind, r io.Reader) (engine.DroneEvent, bool, error) {
	var p struct {
		Tokens int `json:"tokens"`
	}
	if err := json.UnmarshalRead(r, &p); err != nil {
		return engine.DroneEvent{}, false, err
	}
	return engine.DroneEvent{Kind: engine.TurnEnded, Tokens: p.Tokens}, true, nil
}

func (stub) Launch(s engine.LaunchSpec) (engine.Launch, error) {
	argv := []string{"--stub-model", s.Model, "--new", s.SessionID}
	if s.Resume {
		argv[2] = "--resume"
	}
	return engine.Launch{Argv: argv, Env: map[string]string{"HIVE_DRONE": s.Drone, "STUB_HOME": s.Home}}, nil
}

// Cleanup leaves a mark in HIVE_DIR for each drone it was called for.
func (stub) Cleanup(_ context.Context, m *drone.Meta) error {
	f, err := os.OpenFile(filepath.Join(os.Getenv("HIVE_DIR"), "stub-cleaned"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(m.Get("name") + "\n")
	return err
}

func TestLifecycleTakesItsLaunchFromTheEngine(t *testing.T) {
	d := swarm(t)
	if code, out, errs := run(t, "spawn", "delta", "--engine", "stub", "--model", "m1"); code != 0 {
		t.Fatalf("spawn: exit %d\n%s%s", code, out, errs)
	}
	starts := callsOf(t, "agent", "start", "delta")
	if len(starts) != 1 || starts[0][slices.Index(starts[0], "--kind")+1] != "stubkind" ||
		!slices.Equal(afterDash(starts[0]), []string{"--stub-model", "m1", "--new", "stub-session"}) {
		t.Fatalf("agent start: %q", starts)
	}
	if env := envOf(callsOf(t, "tab", "create")[0]); env["STUB_HOME"] != os.Getenv("HOME") || env["HIVE_DRONE"] != "delta" || env["HERDR_HIVE_ROLE"] != "drone" || len(env) != 3 {
		t.Errorf("pane env: %v", env)
	}
	meta, _ := drone.LoadMeta(filepath.Join(d, "drones/delta/meta.json"))
	if meta.Get("engine") != "stub" || meta.Get("model") != "m1" || meta.Get("account") != "" {
		t.Errorf("meta: %s", meta.JQ())
	}

	if code, out, errs := run(t, "revive", "delta"); code != 0 {
		t.Fatalf("revive: exit %d\n%s%s", code, out, errs)
	}
	starts = callsOf(t, "agent", "start", "delta")
	if len(starts) != 2 || !slices.Equal(afterDash(starts[1]), []string{"--stub-model", "m1", "--resume", "stub-session"}) {
		t.Errorf("revive's agent start: %q", starts)
	}

	if code, out, errs := run(t, "kill", "delta"); code != 0 {
		t.Fatalf("kill: exit %d\n%s%s", code, out, errs)
	}
	// A dead stub drone pruned: the engine cleans up after it too.
	os.MkdirAll(filepath.Join(d, "drones/echo"), 0o755)
	os.WriteFile(filepath.Join(d, "drones/echo/meta.json"), []byte(`{"name":"echo","pane_id":"w7:p7","engine":"stub"}`), 0o644)
	t.Setenv("FAKE_DEAD_PANES", "w7:p7")
	if code, out, errs := run(t, "prune", "echo"); code != 0 {
		t.Fatalf("prune: exit %d\n%s%s", code, out, errs)
	}
	// A stub drone that died without kill or prune: clean cleans up after it.
	os.MkdirAll(filepath.Join(d, "drones/foxtrot"), 0o755)
	os.WriteFile(filepath.Join(d, "drones/foxtrot/meta.json"), []byte(`{"name":"foxtrot","pane_id":"w8:p8","engine":"stub"}`), 0o644)
	os.WriteFile(filepath.Join(d, "drones/foxtrot/report.md"), []byte("STATUS: DONE\n"), 0o644)
	t.Setenv("FAKE_DEAD_PANES", "w7:p7 w8:p8")
	if code, out, errs := run(t, "clean"); code != 0 {
		t.Fatalf("clean: exit %d\n%s%s", code, out, errs)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "stub-cleaned")); string(b) != "delta\necho\nfoxtrot\n" {
		t.Errorf("cleaned up after: %q", strings.Split(string(b), "\n"))
	}
}
