package install

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/engine/opencode"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/internal/pyjson"
)

// box is a throwaway machine: a HOME, stand-ins for systemctl and herdr on a PATH of their own,
// and a "hive" binary that answers `version`.
type box struct {
	t               *testing.T
	home, bin, hive string
	systemctlLog    string
	out, err        bytes.Buffer
	plugins         *plugin.Registry
}

func newBox(t *testing.T) *box {
	t.Helper()
	root := t.TempDir()
	b := &box{t: t, home: filepath.Join(root, "home"), bin: filepath.Join(root, "bin"), hive: filepath.Join(root, "hive-new"),
		systemctlLog: filepath.Join(root, "systemctl.log")}
	for _, d := range []string{b.home, b.bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// systemctl: logs every call; a timer counts as enabled once `enable` ran for it.
	b.script("systemctl", `echo "$*" >>"`+b.systemctlLog+`"
case "$*" in
*is-system-running*) echo running ;;
*is-enabled*) [ -e "`+root+`/enabled-$4" ] || exit 1 ;;
*enable\ --now*) : >"`+root+`/enabled-$4" ;;
esac
exit 0`)
	b.script("herdr", `case "$*" in
--version) echo "herdr 0.9.5" ;;
"status server") echo "status: running" ;;
"integration status") echo "claude: current" ;;
esac
exit 0`)
	b.script("claude", "exit 0")
	if err := os.WriteFile(b.hive, []byte("#!/bin/sh\necho hive test-build\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *box) script(name, body string) {
	if err := os.WriteFile(filepath.Join(b.bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		b.t.Fatal(err)
	}
}

func (b *box) hiveDir() string { return filepath.Join(b.home, ".herdr-hive") }

func (b *box) install(managed bool) {
	b.t.Helper()
	b.out.Reset()
	b.err.Reset()
	env := map[string]string{"PATH": b.bin + ":/usr/bin:/bin"}
	err := Run(context.Background(), Options{
		Managed: managed, Home: b.home, HiveDir: b.hiveDir(), Exe: b.hive,
		Completion: map[string][]byte{"bash": []byte("# bash completion\n"), "zsh": []byte("#compdef hive\n")},
		Systemctl:  filepath.Join(b.bin, "systemctl"), Herdr: filepath.Join(b.bin, "herdr"),
		Claude: filepath.Join(b.bin, "claude"), Zsh: filepath.Join(b.bin, "no-zsh"),
		Getenv: func(k string) string { return env[k] },
		Out:    &b.out, Err: &b.err, Plugins: b.plugins,
	})
	if err != nil {
		b.t.Fatalf("install: %v\n%s%s", err, b.out.String(), b.err.String())
	}
}

// snapshot is every entry under home: kind, mode, inode, modification time and content hash.
func (b *box) snapshot() map[string]string {
	b.t.Helper()
	snap := map[string]string{}
	filepath.WalkDir(b.home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			b.t.Fatal(err)
		}
		fi, _ := os.Lstat(p)
		st := fi.Sys().(*syscall.Stat_t)
		v := fmt.Sprintf("%s ino=%d mtime=%d", fi.Mode(), st.Ino, fi.ModTime().UnixNano())
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			l, _ := os.Readlink(p)
			v += " -> " + l
		case fi.Mode().IsRegular():
			data, _ := os.ReadFile(p)
			v += fmt.Sprintf(" %x", sha256.Sum256(data))
		}
		snap[strings.TrimPrefix(p, b.home)] = v
		return nil
	})
	return snap
}

func (b *box) read(rel string) string {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join(b.home, rel))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

func (b *box) log() string {
	data, _ := os.ReadFile(b.systemctlLog)
	return string(data)
}

func TestManagedInstall(t *testing.T) {
	b := newBox(t)
	if err := os.MkdirAll(b.hiveDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(b.hiveDir(), "hive.conf"), []byte("HIVE_CLEAN_TIMER=dry-run\n"), 0o644)
	// A schedule job made by a hive elsewhere, and a ClickUp timer with no ClickUp config.
	units := filepath.Join(b.home, ".config", "systemd", "user")
	os.MkdirAll(filepath.Join(b.hiveDir(), "schedule", "nightly"), 0o755)
	os.MkdirAll(units, 0o755)
	os.WriteFile(filepath.Join(b.hiveDir(), "schedule", "nightly", "job.json"),
		[]byte(`{"name":"nightly","front":"","calendar":"daily","cwd":"/","command":["true"],"from":"nightly","created":"x"}`), 0o644)
	os.WriteFile(filepath.Join(units, "hive-schedule-nightly.timer"), []byte("old\n"), 0o644)
	os.WriteFile(filepath.Join(units, "hive-schedule-nightly.service"), []byte("ExecStart=\"/elsewhere/hive-go\" schedule run nightly\n"), 0o644)
	os.WriteFile(filepath.Join(units, "hive-clickup-sync.timer"), []byte("x\n"), 0o644)
	os.WriteFile(filepath.Join(units, "hive-clickup-sync.service"), []byte("x\n"), 0o644)

	b.install(true)

	skill := filepath.Join(b.home, ".claude", "skills", "hivemind")
	if got := b.read(".claude/skills/hivemind/hive"); !strings.Contains(got, "test-build") {
		t.Errorf("the binary was not installed: %q", got)
	}
	if l, _ := os.Readlink(filepath.Join(b.home, ".local", "bin", "hive")); l != filepath.Join(skill, "hive") {
		t.Errorf("~/.local/bin/hive -> %q", l)
	}
	for _, f := range []string{"SKILL.md", "coord-creed.md", "coord-CLAUDE.md", "coord-settings.json", "drone-settings.json", "accounts.conf.example"} {
		if _, err := os.Stat(filepath.Join(skill, f)); err != nil {
			t.Errorf("data file %s missing", f)
		}
	}
	shim := b.read(".claude/skills/hivemind/coord-mail-wake.sh")
	if shim != "#!/bin/sh\nexec \"$HOME/.local/bin/hive\" hook coord-mail-wake \"$@\"\n" {
		t.Errorf("coord-mail-wake.sh shim: %q", shim)
	}
	if fi, _ := os.Stat(filepath.Join(skill, "drone-ping.sh")); fi == nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("drone-ping.sh shim is not executable")
	}
	if got := b.read(".herdr-hive/" + opencode.PluginDir + "/" + opencode.StampFile); got != opencode.PluginVersion()+"\n" {
		t.Errorf("the opencode drone plugin was not installed: stamp %q", got)
	}
	if got := b.read(".local/share/bash-completion/completions/hive"); got != "# bash completion\n" {
		t.Errorf("bash completion: %q", got)
	}
	if got := b.read(".local/share/zsh/site-functions/_hive"); got != "#compdef hive\n" {
		t.Errorf("zsh completion: %q", got)
	}
	if got := b.read(".config/systemd/user/hive-sweep.service"); !strings.Contains(got, "ExecStart=%h/.claude/skills/hivemind/hive sweep\n") {
		t.Errorf("hive-sweep.service: %s", got)
	}
	if got := b.read(".config/systemd/user/hive-clean.service"); !strings.Contains(got, "ExecStart=%h/.claude/skills/hivemind/hive clean --timer\n") {
		t.Errorf("hive-clean.service: %s", got)
	}
	if got := b.read(".config/systemd/user/hive-schedule-nightly.service"); !strings.Contains(got, `ExecStart="`+filepath.Join(skill, "hive")+`" schedule run nightly`) {
		t.Errorf("the schedule job does not run the installed hive: %s", got)
	}
	if _, err := os.Stat(filepath.Join(units, "hive-clickup-sync.timer")); err == nil {
		t.Errorf("hive-clickup-sync.timer stayed without a ClickUp config")
	}
	for _, want := range []string{"enable --now hive-sweep.timer", "enable --now hive-clean.timer", "disable --now hive-clickup-sync.timer", "daemon-reload"} {
		if !strings.Contains(b.log(), want) {
			t.Errorf("systemctl was not asked to %s:\n%s", want, b.log())
		}
	}
	// chezmoi's files are not touched.
	for _, f := range []string{".claude/settings.json", ".claude/CLAUDE.md", ".herdr-hive/coord/CLAUDE.md"} {
		if _, err := os.Stat(filepath.Join(b.home, f)); err == nil {
			t.Errorf("a managed install wrote %s", f)
		}
	}

	// Second run: nothing changes, nothing is reloaded or enabled again.
	before := b.snapshot()
	os.Remove(b.systemctlLog)
	b.install(true)
	after := b.snapshot()
	for p, v := range after {
		if before[p] != v {
			t.Errorf("second run changed %s:\n  %s\n  %s", p, before[p], v)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			t.Errorf("second run removed %s", p)
		}
	}
	if strings.Contains(b.log(), "daemon-reload") || strings.Contains(b.log(), "enable --now") {
		t.Errorf("second run asked systemctl for more than checks:\n%s", b.log())
	}
}

const chezmoiWake = `[ ! -f "$HOME/.claude/skills/hivemind/coord-mail-wake.sh" ] || bash "$HOME/.claude/skills/hivemind/coord-mail-wake.sh"`

func TestPlainInstallMergesSettingsOnce(t *testing.T) {
	b := newBox(t)
	os.MkdirAll(filepath.Join(b.home, ".claude"), 0o755)
	// chezmoi's wiring for two events, an install.sh duplicate of one, a Go-form alias, and
	// entries that are not hive's.
	settings := `{
  "model": "opus",
  "hooks": {
    "Stop": [
      {"matcher": "*", "hooks": [{"type": "command", "command": "` + strings.ReplaceAll(chezmoiWake, `"`, `\"`) + `", "asyncRewake": true, "timeout": 604800}]},
      {"matcher": "*", "hooks": [{"type": "command", "command": "bash \"$HOME/.claude/skills/hivemind/coord-mail-wake.sh\"", "timeout": 604800}]},
      {"matcher": "*", "hooks": [{"type": "command", "command": "\"$HOME/.local/bin/hive\" hook mail-check", "timeout": 15}]}
    ],
    "PreCompact": [
      {"matcher": "auto|manual", "hooks": [
        {"type": "command", "command": "bash \"$HOME/.claude/skills/hivemind/coord-compact-brief.sh\"", "timeout": 10},
        {"type": "command", "command": "bash \"$HOME/.claude/hooks/compact-style.sh\"", "timeout": 5}
      ]}
    ]
  },
  "enabledPlugins": {"x": true}
}
`
	os.WriteFile(filepath.Join(b.home, ".claude", "settings.json"), []byte(settings), 0o644)

	b.install(false)

	doc, err := pyjson.Decode([]byte(b.read(".claude/settings.json")))
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{} // event/hook name → entries
	hooksV, _ := doc.Get("hooks")
	for _, ev := range hooksV.Obj {
		for _, g := range ev.Value.Arr {
			hs, _ := g.Get("hooks")
			for _, h := range hs.Arr {
				c, _ := h.Get("command")
				n := HookName(c.Str)
				if n == "" {
					n = c.Str
				}
				count[ev.Name+"/"+n]++
			}
		}
	}
	for _, w := range globalHooks {
		if count[w.event+"/"+w.name] != 1 {
			t.Errorf("%s/%s wired %d times", w.event, w.name, count[w.event+"/"+w.name])
		}
	}
	if count[`PreCompact/bash "$HOME/.claude/hooks/compact-style.sh"`] != 1 {
		t.Errorf("a hook that is not hive's was lost")
	}
	if m, _ := doc.Get("model"); m == nil || m.Str != "opus" || doc.Obj[0].Name != "model" {
		t.Errorf("the other settings were not kept in place")
	}
	if !strings.Contains(b.out.String(), "duplicates removed: 1") {
		t.Errorf("the duplicate wake hook was not reported: %s", b.out.String())
	}
	for _, f := range []string{".claude/CLAUDE.md", ".herdr-hive/coord/CLAUDE.md"} {
		if _, err := os.Stat(filepath.Join(b.home, f)); err != nil {
			t.Errorf("a plain install did not write %s", f)
		}
	}

	before := b.read(".claude/settings.json")
	baks, _ := filepath.Glob(filepath.Join(b.home, ".claude", "settings.json.bak-hook-*"))
	time.Sleep(1100 * time.Millisecond) // a new backup stamp, were one written
	b.install(false)
	if got := b.read(".claude/settings.json"); got != before {
		t.Errorf("second run changed settings.json:\n%s", got)
	}
	if again, _ := filepath.Glob(filepath.Join(b.home, ".claude", "settings.json.bak-hook-*")); len(again) != len(baks) {
		t.Errorf("second run backed the settings up again")
	}
	if !strings.Contains(b.out.String(), "added: none") {
		t.Errorf("second run added hooks: %s", b.out.String())
	}
	if n := strings.Count(b.read(".claude/CLAUDE.md"), "## Hivemind — commanding a swarm"); n != 1 {
		t.Errorf("CLAUDE.md holds the Hivemind section %d times", n)
	}
}

// A process running the old binary keeps running, and the path names the new one.
func TestReplaceBinaryLeavesARunningProcess(t *testing.T) {
	dir := t.TempDir()
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	data, _ := os.ReadFile(sleep)
	dst := filepath.Join(dir, "hive")
	os.WriteFile(dst, data, 0o755)
	cmd := exec.Command(dst, "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	time.Sleep(100 * time.Millisecond)
	src := filepath.Join(dir, "new")
	os.WriteFile(src, []byte("#!/bin/sh\necho new\n"), 0o755)

	changed, err := ReplaceBinary(src, dst)
	if err != nil || !changed {
		t.Fatalf("ReplaceBinary: %v, changed %v", err, changed)
	}
	if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Errorf("the running process died: %v", err)
	}
	if out, _ := exec.Command(dst).Output(); string(out) != "new\n" {
		t.Errorf("the path does not run the new binary: %q", out)
	}
	if changed, _ := ReplaceBinary(src, dst); changed {
		t.Errorf("the same bytes were installed again")
	}
}

func TestHookName(t *testing.T) {
	for cmd, want := range map[string]string{
		chezmoiWake: "coord-mail-wake",
		`bash "$HOME/.claude/skills/hivemind/coord-creed-inject.sh"`:                       "coord-creed-inject",
		`bash "$HOME/.claude/skills/hivemind/drone-ping.sh" done`:                          "drone-ping",
		`[ ! -x "$HOME/.local/bin/hive" ] || "$HOME/.local/bin/hive" hook coord-mail-wake`: "coord-mail-wake",
		`"$HOME/.local/bin/hive" hook mail-check`:                                          "coord-mail-check",
		`hive hook drone-turn`: "drone-ping",
		`/home/u/.claude/skills/hivemind/coord-compact-brief.sh`:  "coord-compact-brief",
		`bash "$HOME/.claude/hooks/compact-style.sh"`:             "",
		`bash "$HOME/.claude/hooks/herdr-agent-state.sh" session`: "",
		`hive hook no-such-hook`:                                  "",
		`bash /x/coord-something-else.sh`:                         "",
	} {
		if got := HookName(cmd); got != want {
			t.Errorf("HookName(%q) = %q, want %q", cmd, got, want)
		}
	}
}

// The cases of the old lib/herdr-pings.py, which this replaces.
func TestHerdrPings(t *testing.T) {
	for _, c := range []struct{ config, want string }{
		{"", "off on"}, // no file: herdr's defaults
		{"[ui.toast]\ndelivery = \"system\"\n\n[ui.sound]\nenabled = false\n", "system off"},
		{"[ui.sound]\nenabled = false\n\n[ui.sound.agents]\nclaude = \"on\"\n", "off on"},
		{"[ui.sound.agents]\nclaude = \"off\"\n", "off off"},
		{"\ufeff[ui.toast]\ndelivery = \"system\"\n", "system on"},
		{"[ui.toast\ndelivery = \n", "unknown unknown"},
		{"[ui]\ntoast.delivery = 'system' # dotted key, comment\n", "system on"},
	} {
		path := filepath.Join(t.TempDir(), "config.toml")
		if c.config != "" {
			os.WriteFile(path, []byte(c.config), 0o644)
		}
		toast, sound, ok := HerdrPings(path)
		got := "unknown unknown"
		if ok {
			got = toast + " off"
			if sound {
				got = toast + " on"
			}
		}
		if got != c.want {
			t.Errorf("%q: got %q, want %q", c.config, got, c.want)
		}
	}
}

// A binary that cannot be installed leaves the hook scripts as they were: a shim written ahead of
// the binary would exec the old (bash) hive, which has no `hook` command, and every hook on the
// machine would go silent.
func TestNoShimWithoutTheBinary(t *testing.T) {
	b := newBox(t)
	skill := filepath.Join(b.home, ".claude", "skills", "hivemind")
	os.MkdirAll(skill, 0o755)
	old := []byte("#!/usr/bin/env bash\n# the bash hook\n")
	os.WriteFile(filepath.Join(skill, "coord-mail-wake.sh"), old, 0o644)
	if err := os.Chmod(b.hive, 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(b.hive); err == nil {
		t.Skip("running with permissions that read a mode-000 file")
	}
	err := Run(context.Background(), Options{
		Managed: true, Home: b.home, HiveDir: b.hiveDir(), Exe: b.hive,
		Completion: map[string][]byte{"bash": nil, "zsh": nil},
		Systemctl:  filepath.Join(b.bin, "systemctl"), Zsh: filepath.Join(b.bin, "no-zsh"),
		Getenv: func(string) string { return "" }, Out: &b.out, Err: &b.err,
	})
	if err == nil {
		t.Fatal("install succeeded with an unreadable binary")
	}
	if got, _ := os.ReadFile(filepath.Join(skill, "coord-mail-wake.sh")); !bytes.Equal(got, old) {
		t.Errorf("a shim was written although the binary was not installed: %q", got)
	}
	for _, s := range []string{"coord-mail-check.sh", "drone-ping.sh"} {
		if _, err := os.Stat(filepath.Join(skill, s)); err == nil {
			t.Errorf("%s was written although the binary was not installed", s)
		}
	}
}

// The jobs of an enabled plugin get units that run hive plugin run, with a machine's calendar
// override; its skill.doc text joins the site's in SKILL.local.md. Disabled again, its units go.
func TestPluginJobUnitsAndSkillDoc(t *testing.T) {
	b := newBox(t)
	hd := b.hiveDir()
	src, _ := os.ReadFile("../../tests/plugins/hive-echo")
	os.MkdirAll(filepath.Join(hd, "plugins/bin"), 0o755)
	os.WriteFile(filepath.Join(hd, "plugins/bin/hive-echo"), src, 0o755)
	os.MkdirAll(filepath.Join(hd, "text"), 0o755)
	os.WriteFile(filepath.Join(hd, "text/skill.doc.md"), []byte("Site doc.\n"), 0o644)
	load := func(conf string) {
		os.WriteFile(filepath.Join(hd, "hive.conf"), []byte(conf), 0o644)
		env := map[string]string{"HOME": b.home, "HIVE_DIR": hd}
		cfg, _ := config.LoadEnv(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
		b.plugins = plugin.Load(cfg, nil, "hive")
	}
	load("HIVE_PLUGINS=echo\nHIVE_JOB_ECHO_SLEEPY_CALENDAR=hourly; *-*-* 12:00\n")
	b.install(true)
	units := ".config/systemd/user/"
	if got := b.read(units + "hive-echo-tick.service"); !strings.Contains(got, "ExecStart=%h/.claude/skills/hivemind/hive plugin run echo tick\n") ||
		!strings.HasPrefix(got, "# hive plugin job echo tick\n") {
		t.Errorf("tick service:\n%s", got)
	}
	if got := b.read(units + "hive-echo-tick.timer"); !strings.Contains(got, "OnCalendar=*:0/5\nOnCalendar=Mon *-*-* 07:00\n") {
		t.Errorf("tick timer:\n%s", got)
	}
	if got := b.read(units + "hive-echo-sleepy.timer"); !strings.Contains(got, "OnCalendar=hourly\nOnCalendar=*-*-* 12:00\nAccuracySec") {
		t.Errorf("sleepy timer (calendar overridden):\n%s", got)
	}
	if got := b.read(".claude/skills/hivemind/SKILL.local.md"); got != "Site doc.\n\nECHO TEXT skill.doc\n" {
		t.Errorf("SKILL.local.md: %q", got)
	}
	for _, want := range []string{"enable --now hive-echo-sleepy.timer", "enable --now hive-echo-tick.timer"} {
		if !strings.Contains(b.log(), want) {
			t.Errorf("systemctl log lacks %q:\n%s", want, b.log())
		}
	}

	os.Remove(b.systemctlLog)
	load("")
	b.install(true)
	for _, u := range []string{"hive-echo-tick.service", "hive-echo-tick.timer", "hive-echo-sleepy.timer"} {
		if _, err := os.Stat(filepath.Join(b.home, units, u)); err == nil {
			t.Errorf("%s stayed after the plugin was disabled", u)
		}
	}
	if !strings.Contains(b.log(), "disable --now hive-echo-tick.timer") || !strings.Contains(b.log(), "daemon-reload") {
		t.Errorf("systemctl log:\n%s", b.log())
	}
	if got := b.read(".claude/skills/hivemind/SKILL.local.md"); got != "Site doc.\n" {
		t.Errorf("SKILL.local.md without the plugin: %q", got)
	}
	if _, err := os.Stat(filepath.Join(b.home, units, "hive-sweep.timer")); err != nil {
		t.Errorf("hive's own timer went with the plugin's: %v", err)
	}
}

// The services run against the swarm the installer was pointed at: a cleanup timer enabled because
// HIVE_DIR/hive.conf says dry-run must not run against ~/.herdr-hive, where it deletes for real.
func TestTimerServicesCarryHiveDir(t *testing.T) {
	b := newBox(t)
	other := filepath.Join(t.TempDir(), "swarm 100%")
	os.MkdirAll(other, 0o755)
	os.WriteFile(filepath.Join(other, "hive.conf"), []byte("HIVE_CLEAN_TIMER=dry-run\n"), 0o644)
	err := Run(context.Background(), Options{
		Managed: true, Home: b.home, HiveDir: other, Exe: b.hive,
		Completion: map[string][]byte{"bash": nil, "zsh": nil},
		Systemctl:  filepath.Join(b.bin, "systemctl"), Zsh: filepath.Join(b.bin, "no-zsh"),
		Getenv: func(string) string { return "" }, Out: &b.out, Err: &b.err,
	})
	if err != nil {
		t.Fatalf("install: %v\n%s%s", err, b.out.String(), b.err.String())
	}
	want := `Environment="HIVE_DIR=` + strings.ReplaceAll(other, "%", "%%") + `"` + "\n"
	for _, u := range []string{"hive-clean.service", "hive-sweep.service"} {
		if got := b.read(".config/systemd/user/" + u); !strings.Contains(got, want) {
			t.Errorf("%s does not pin HIVE_DIR (%q):\n%s", u, want, got)
		}
	}
	b.install(true) // the default swarm under HOME is named through %h
	if got := b.read(".config/systemd/user/hive-clean.service"); !strings.Contains(got, `Environment="HIVE_DIR=%h/.herdr-hive"`+"\n") {
		t.Errorf("hive-clean.service for the default swarm:\n%s", got)
	}
}

// Wiring the hooks into a private settings.json keeps it private: it can hold API keys.
func TestSettingsKeepTheirMode(t *testing.T) {
	b := newBox(t)
	os.MkdirAll(filepath.Join(b.home, ".claude"), 0o755)
	p := filepath.Join(b.home, ".claude", "settings.json")
	os.WriteFile(p, []byte(`{"env": {"ANTHROPIC_API_KEY": "secret"}}`+"\n"), 0o600)
	b.install(false)
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.read(".claude/settings.json"), "hook coord-mail-check") {
		t.Fatalf("the hooks were not added:\n%s", b.read(".claude/settings.json"))
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("settings.json is %v after install, was 0600", fi.Mode().Perm())
	}
}

// Registrations of one hook under different matchers are distinct: none is removed as a duplicate,
// and a narrower one does not stand in for hive's own registration.
func TestMergeKeepsRegistrationsUnderDistinctMatchers(t *testing.T) {
	wake := strings.ReplaceAll(HookCommand("coord-mail-wake"), `"`, `\"`)
	in := `{"hooks": {"SessionStart": [
  {"matcher": "startup", "hooks": [{"type": "command", "command": "` + wake + `"}]},
  {"matcher": "resume", "hooks": [{"type": "command", "command": "` + wake + `"}]}
]}}`
	out, r, err := MergeSettings([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := pyjson.Decode(out)
	hooksV, _ := doc.Get("hooks")
	ss, _ := hooksV.Get("SessionStart")
	var got []string
	for _, g := range ss.Arr {
		m, _ := g.Get("matcher")
		hs, _ := g.Get("hooks")
		for _, h := range hs.Arr {
			if c, _ := h.Get("command"); HookName(c.Str) == "coord-mail-wake" {
				got = append(got, m.Str)
			}
		}
	}
	want := []string{"startup", "resume", "startup|resume|clear|compact|fork"}
	if strings.Join(got, " ") != strings.Join(want, " ") || r.Removed != 0 {
		t.Errorf("SessionStart coord-mail-wake under %q (removed %d), want %q", got, r.Removed, want)
	}
}
