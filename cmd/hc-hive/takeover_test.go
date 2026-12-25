package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/lock"
)

// A machine that had the classic hive: one gate and the owner's files while it is installed, and everything
// in ~/.hc-hive after the install that finds it gone.
func TestTakeOver(t *testing.T) {
	home := t.TempDir()
	at := func(rel string) string { return filepath.Join(home, rel) }
	put := func(rel, text string, mode os.FileMode) {
		t.Helper()
		os.MkdirAll(filepath.Dir(at(rel)), 0o755)
		if err := os.WriteFile(at(rel), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"HC_HIVE_TEST_MAIN=1", "HOME=" + home, "PATH=/usr/bin:/bin", "HC_SOCKET=" + at("no-core.sock"), "HERDR_APP_HOME=" + at("no-app")}
	command := func(extra string, args ...string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = append(append([]string{}, env...), strings.Fields(extra)...)
		return cmd
	}
	run := func(extra string, args ...string) (int, string) {
		cmd := command(extra, args...)
		out, _ := cmd.CombinedOutput()
		return cmd.ProcessState.ExitCode(), string(out)
	}
	read := func(rel string) string { b, _ := os.ReadFile(at(rel)); return string(b) }
	has := func(what, text, want string) {
		t.Helper()
		if !strings.Contains(text, want) {
			t.Errorf("%s: no %q in\n%s", what, want, text)
		}
	}

	old := map[string]string{
		"hive.conf": "HIVE_GATE_CAPACITY=1\nHIVE_MODEL=fable\nHIVE_EFFORT=high\nHIVE_PLUGINS=clickup,peers\n" +
			"HIVE_REPORT_ARCHIVE=~/.herdr-hive/reports/{drone}.md\nHIVE_COORD_STYLE=~/.herdr-hive/my card.md\nHIVE_WATCH_ALL=1\nHIVE_RULES_FILE_PREFIXES=site-,\n",
		"accounts.conf":           "account default prio=1\naccount alt prio=2\n",
		"rules/site-repo.md":      "- the site's block\n",
		"text/coord.creed.md":     "SITE-CREED\n",
		"coord/style.md":          "STYLE\n",
		"coord/ops/style.md":      "STYLE-OPS\n",
		"coord/ops/CLAUDE.md":     "Run `hive status` first.\n",
		"fronts/ops/description":  "Operations\n",
		"clickup/config":          "token_file = \"~/.herdr-hive/secrets/cu\"\n",
		"secrets/cu":              "secret\n", // it and the card are there only because a setting names them
		"my card.md":              "CARD\n",
		"of-mine":                 "named by a file ~/.hc-hive has\n",
		"clickup/closed/state":    "s\n",
		"slack-watch-last.txt":    "D1 1.0\n",
		"gate.queue":              "kafka\n",
		"drones/kafka/meta.json":  `{"name":"kafka","pane_id":"w1:p1"}`,
		"mail/coord/1-kafka.json": "{}",
		"peers.conf":              "self x\n",
	}
	for f, text := range old {
		put(".herdr-hive/"+f, text, 0o644)
	}
	os.Chmod(at(".herdr-hive/secrets/cu"), 0o600)
	os.Chmod(at(".herdr-hive/secrets"), 0o700)
	os.Chmod(at(".herdr-hive/hive.conf"), 0o600)
	os.Chmod(at(".herdr-hive/clickup/closed"), 0o555)
	defer func() { // or the test's home cannot be removed
		closed, _ := filepath.Glob(at(".h*/clickup/closed"))
		for _, d := range closed {
			os.Chmod(d, 0o755)
		}
	}()
	put("elsewhere.md", "Shared\n", 0o644)
	os.Symlink(at("elsewhere.md"), at(".herdr-hive/coord/linked.md"))
	put(".claude/settings.json", `{"hooks":{"Stop":[{"hooks":[{"command":"\"$HOME/.local/bin/hive\" hook coord-mail-check"}]}]}}`, 0o644)
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	os.Chtimes(at(".herdr-hive/clickup/config"), past, past)
	put(".hc-hive/hive.conf", "HIVE_MODEL=opus\n", 0o644)
	put(".hc-hive/coord/style.md", "MY-STYLE\n", 0o644)
	put(".hc-hive/slack-watch.conf", "own = ~/.herdr-hive/of-mine\n", 0o644)
	put(".herdr-hive/gate.log", "2026-12-24T10:00:00+01:00 kafka ENTER tests\n", 0o644)
	put(".local/bin/hive", "", 0o755)
	put("brief.md", "Rules: repo\n", 0o644)

	// The classic hive is installed.
	code, out := run("", "install")
	if code != 0 {
		t.Fatalf("install: %d\n%s", code, out)
	}
	has("install beside the classic hive", out, "the classic hive is still installed")
	if code, out = run("HIVE_DRONE=d1", "gate", "enter", "build"); code != 3 {
		t.Errorf("the classic drone's window does not count (%d):\n%s", code, out)
	}
	_, out = run("", "task", "d1", at("brief.md"))
	has("the owner's blocks, in the vocabulary beside them", out, "from site-repo.md")
	_, out = run("", "accounts")
	has("the owner's accounts", out, "alt ")

	// Only a unit of the classic hive's schedule is left, then nothing but a drone.
	os.Remove(at(".local/bin/hive"))
	unit := ".config/systemd/user/hive-schedule-x.service"
	put(unit, "[Service]\nExecStart=\""+at(".local/bin/hive")+"\" schedule run x\n", 0o644)
	if _, out = run("", "install"); !strings.Contains(out, "hive-schedule-x.service (runs the classic hive)") {
		t.Errorf("the unit does not count as the classic hive:\n%s", out)
	}
	os.Remove(at(unit))
	drone := exec.Command("sleep", "60")
	drone.Env = []string{"HOME=" + home, "HIVE_DRONE=still-there"}
	if err := drone.Start(); err != nil {
		t.Fatal(err)
	}
	defer drone.Wait()
	defer drone.Process.Kill()
	put(".hc-hive/clickup/.hc-takeover.killed", "tok", 0o600)
	put(".hc-hive/text/unreadable.md", "MINE\n", 0)
	// It fails first, at the second of the rule blocks: hc-hive goes on with the old ones, none missing.
	put(".herdr-hive/rules/a-first.md", "- first\n", 0o644)
	os.Chmod(at(".herdr-hive/rules/site-repo.md"), 0)
	if code, out = run("", "install"); code == 0 {
		t.Errorf("a file that cannot be read is skipped:\n%s", out)
	}
	os.Chmod(at(".herdr-hive/rules/site-repo.md"), 0o644)
	_, out = run("", "task", "d1", at("brief.md"))
	has("the blocks after a takeover that failed", out, "from site-repo.md")
	put(".herdr-hive/text/unreadable.md", "THEIRS\n", 0o644)
	code, out = run("", "install")
	if code != 0 {
		t.Fatalf("install: %d\n%s", code, out)
	}
	os.Chmod(at(".hc-hive/text/unreadable.md"), 0o644)
	if got := read(".hc-hive/text/unreadable.md"); got != "MINE\n" {
		t.Errorf("a file that cannot be read is replaced: %q", got)
	}
	if _, err := os.Stat(at(".hc-hive/clickup/.hc-takeover.killed")); err == nil {
		t.Error("the temporary file of a killed takeover is still there")
	}
	for _, want := range []string{"HIVE_EFFORT=high taken over", "HIVE_WATCH_ALL is left out", "HIVE_MODEL=opus stays; the classic hive had fable",
		"coord/ops/CLAUDE.md names commands of the classic hive", "coord/style.md was there and stays", "coord/linked.md is a link to ",
		".claude/settings.json still runs hooks of the classic hive", "the classic drone still-there still runs", "with the classic drones, mail and archives"} {
		has("the takeover's words", out, want)
	}
	if _, err := os.Stat(at(".herdr-hive")); err == nil {
		t.Error("~/.herdr-hive is still there")
	}
	retired, _ := filepath.Glob(at(".herdr-hive.retired-*"))
	if len(retired) != 1 {
		t.Fatalf("retired directories: %v", retired)
	}
	for f, text := range old {
		if b, _ := os.ReadFile(filepath.Join(retired[0], f)); string(b) != text {
			t.Errorf("the retired %s is not as it was", f)
		}
	}
	for f, want := range map[string]string{
		"hive.conf": "HIVE_MODEL=opus\n# taken over from the classic hive\nHIVE_GATE_CAPACITY=1\nHIVE_EFFORT=high\nHIVE_PLUGINS=clickup\n" +
			"HIVE_REPORT_ARCHIVE=~/.hc-hive/reports/{drone}.md\nHIVE_COORD_STYLE=~/.hc-hive/my card.md\nHIVE_RULES_FILE_PREFIXES=site-,\n",
		"clickup/config":         "token_file = \"~/.hc-hive/secrets/cu\"\n",
		"my card.md":             "CARD\n",
		"slack-watch.conf":       "own = ~/.hc-hive/of-mine\n",
		"of-mine":                "named by a file ~/.hc-hive has\n",
		"clickup/closed/state":   "s\n",
		"coord/linked.md":        "Shared\n",
		"coord/style.md":         "MY-STYLE\n",
		"coord/ops/style.md":     "STYLE-OPS\n",
		"text/coord.creed.md":    "SITE-CREED\n",
		"fronts/ops/description": "Operations\n",
		"slack-watch-last.txt":   "D1 1.0\n",
		"gate.log":               "2026-12-24T10:00:00+01:00 kafka ENTER tests\n",
		"gate.queue":             "kafka\n",
		"peers.conf":             "",
		"drones/kafka/meta.json": "",
	} {
		if got := read(".hc-hive/" + f); got != want {
			t.Errorf("%s is %q, want %q", f, got, want)
		}
	}
	for f, want := range map[string]os.FileMode{"secrets/cu": 0o600, "secrets": 0o700, "hive.conf": 0o600, "clickup/closed": 0o555} {
		if fi, err := os.Stat(at(".hc-hive/" + f)); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want mode %v", f, fi, err, want)
		}
	}
	if fi, err := os.Stat(at(".hc-hive/clickup/config")); err != nil || !fi.ModTime().Equal(past) {
		t.Errorf("a copy does not keep its time: %v", err)
	}
	if code, out = run("HIVE_DRONE=d1", "gate", "enter", "build"); code != 3 {
		t.Errorf("a window open at the takeover is forgotten (%d):\n%s", code, out)
	}
	_, out = run("HIVE_SKIP_GATES=clickup", "task", "d1", at("brief.md"))
	has("the blocks after the takeover", out, "from site-repo.md")
	before := read(".hc-hive/hive.conf")
	if code, out = run("", "install"); code != 0 || read(".hc-hive/hive.conf") != before {
		t.Errorf("a second install changes something (%d):\n%s", code, out)
	}

	// A dotfile manager writes the old directory again, and the install that finds it fails: the gate stays
	// where it is, with its open window, and the new binary is installed.
	put(".herdr-hive/hive.conf", "HIVE_REVIVE_AGAIN=1\n", 0o644)
	os.Rename(at(".hc-hive/hive.conf"), at("dotfile.conf"))
	os.Symlink(at("dotfile.conf"), at(".hc-hive/hive.conf"))
	os.Remove(at(".local/bin/hc-hive"))
	code, out = run("", "install")
	has("the install that fails", out, "HIVE_REVIVE_AGAIN=1")
	if _, err := os.Stat(at(".local/bin/hc-hive")); code == 0 || err != nil {
		t.Errorf("exit %d, the binary: %v\n%s", code, err, out)
	}
	if code, out = run("HIVE_DRONE=d1", "gate", "enter", "build"); code != 3 {
		t.Errorf("a takeover that failed forgets the open window (%d):\n%s", code, out)
	}
	_, out = run("", "coord-start", "--engine", "none")
	has("coord-start beside the old directory", out, ".herdr-hive is there, but the classic hive is not")
	os.Remove(at(".hc-hive/hive.conf"))
	os.Rename(at("dotfile.conf"), at(".hc-hive/hive.conf"))
	if code, out = run("", "install"); code != 0 || strings.Contains(out, "archives") {
		t.Errorf("the second takeover (%d):\n%s", code, out)
	}

	// Two directories again: a call that waits at the old gate while it moves goes on at the new one.
	put(".herdr-hive/gate.log", read(".hc-hive/gate.log"), 0o644)
	unlock, err := lock.Flock(at(".herdr-hive/.gate-lock"), 0)
	if err != nil {
		t.Fatal(err)
	}
	waiting := command("HIVE_DRONE=kafka", "gate", "release")
	if err := waiting.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	os.Rename(at(".herdr-hive"), at("moved"))
	unlock()
	if err := waiting.Wait(); err != nil {
		t.Errorf("the waiting call: %v", err)
	}
	has("the new gate's log", read(".hc-hive/gate.log"), " kafka RELEASE ")
	if b := read("moved/gate.log"); strings.Contains(b, "RELEASE") {
		t.Errorf("the old gate's log got the release:\n%s", b)
	}
}
