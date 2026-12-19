package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/watch"
)

// A site's coord-settings.local.json (what the fkwt patch of coord-settings.json did) lies over
// the shipped settings: objects merge, other values replace, new members follow in their order.
func TestCoordSettingsMergesTheLocalFile(t *testing.T) {
	skill, hive := t.TempDir(), t.TempDir()
	m := paths.Machine{Dir: hive}
	shipped := `{
  "autoCompactEnabled": true,
  "env": {"A": "1", "B": "2"},
  "hooks": {"Stop": [{"command": "guard"}], "UserPromptSubmit": [{"command": "remind"}]}
}`
	os.WriteFile(filepath.Join(skill, "coord-settings.json"), []byte(shipped), 0o644)

	got, err := CoordSettings(m, skill, true)
	if err != nil || got != filepath.Join(skill, "coord-settings.json") {
		t.Fatalf("without a local file: %q, %v; want the shipped file", got, err)
	}

	os.WriteFile(filepath.Join(hive, "coord-settings.local.json"), []byte(`{
  "preferredNotifChannel": "notifications_disabled",
  "env": {"B": "two", "GUARD_MSG": "Kontekst ~{k}k"},
  "hooks": {"Stop": [{"command": "site guard"}]}
}`), 0o644)
	got, err = CoordSettings(m, skill, true)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(got)
	want := `{
  "autoCompactEnabled": true,
  "env": {
    "A": "1",
    "B": "two",
    "GUARD_MSG": "Kontekst ~{k}k"
  },
  "hooks": {
    "Stop": [
      {
        "command": "site guard"
      }
    ],
    "UserPromptSubmit": [
      {
        "command": "remind"
      }
    ]
  },
  "preferredNotifChannel": "notifications_disabled"
}
`
	if string(b) != want {
		t.Fatalf("merged settings:\n%s\nwant:\n%s", b, want)
	}
	// The local file may carry secrets in env: the merge is readable by its owner only.
	if fi, _ := os.Stat(got); fi.Mode().Perm() != 0o600 {
		t.Errorf("merged settings are mode %v, want 0600", fi.Mode().Perm())
	}

	os.WriteFile(filepath.Join(hive, "coord-settings.local.json"), []byte(`[1]`), 0o644)
	if _, err := CoordSettings(m, skill, true); err == nil {
		t.Fatal("a local file that is not an object was accepted")
	}
}

// hive coord --remote retires the local watcher: a letter left in the local mailbox (the ssh
// forward failed) waits for the sweep and never wakes the previous local session.
func TestCoordRemoteRetiresTheLocalWatcher(t *testing.T) {
	swarm(t)
	t.Setenv("HIVE_WATCH_TICK", "0.1")
	t.Setenv("HIVE_WATCH_COALESCE", "0")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	r, err := paths.Resolve(cfg, paths.Args{Command: "watch"})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w := &watch.Watcher{Cfg: cfg, Front: r.Front, Out: &out, PID: os.Getpid()}
	ended := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		ended <- w.Run(ctx, watch.Options{Once: true, Listener: os.Getpid(), Hook: os.Getpid()})
	}()
	for i := 0; !mail.CoordWatched(r.Front, time.Now()); i++ {
		if i > 200 {
			t.Fatal("the watcher never armed")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if code, _, errs := run(t, "coord", "--remote", "coordhost"); code != 0 {
		t.Fatalf("coord --remote: exit %d %s", code, errs)
	}
	if _, err := mail.Put(r.Front.Mailbox("coord"), mail.Letter{From: "beta", To: "coord", Kind: "done", Subject: "stranded"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the local watcher kept listening after the coordinator moved")
	}
	if out.Len() != 0 {
		t.Fatalf("the retired watcher woke the old session: %q", out.String())
	}
	if mail.CoordWatched(r.Front, time.Now()) {
		t.Error("the retired watcher's heartbeat still counts as listening")
	}
}
