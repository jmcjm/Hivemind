package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/plugin"
)

// hc-hive install on a machine that also has today's hive: the enabled plugin's jobs get units, a
// second install changes nothing, a plugin that breaks keeps its timers, a disabled one loses them,
// and no file hc-hive did not write is touched. Where the user's systemd does not read this HOME's
// units, or there is none, nothing is written or switched.
func TestHCUnits(t *testing.T) {
	b := newBox(t)
	hd := filepath.Join(b.home, ".hc-hive")
	const units = ".config/systemd/user/"
	dir := filepath.Join(b.home, units)
	unitPath, state := dir, "running"
	systemctl := func() {
		b.script("systemctl", `echo "$*" >>"`+b.systemctlLog+`"
case "$*" in
*is-system-running*) echo `+state+` ;;
*UnitPath*) echo "/etc/systemd/user `+unitPath+` /usr/lib/systemd/user" ;;
esac`)
	}
	src, err := os.ReadFile("../../tests/plugins/hive-echo")
	if err != nil {
		t.Fatal(err)
	}
	echo := filepath.Join(hd, "plugins/bin/hive-echo")
	os.MkdirAll(filepath.Dir(echo), 0o755)
	os.WriteFile(echo, src, 0o755)
	os.MkdirAll(dir, 0o755)
	theirs := map[string]string{
		"hive-echo-tick.timer":    "# hive plugin job echo tick\n[Timer]\n", // today's hive's
		"hc-hive-own.timer":       "[Timer]\nOnCalendar=daily\n",            // the user's
		"hc-hive-echo-tick.timer": "[Timer]\nOnCalendar=yearly\n",           // the user's, under a name of ours
	}
	for n, text := range theirs {
		os.WriteFile(filepath.Join(dir, n), []byte(text), 0o644)
	}
	swarm := hd // the HIVE_DIR of the install
	install := func(conf string) {
		t.Helper()
		b.out.Reset()
		b.err.Reset()
		os.Remove(b.systemctlLog)
		systemctl()
		env := map[string]string{"HOME": b.home, "HIVE_DIR": hd, "PATH": b.bin + ":/usr/bin:/bin"}
		os.WriteFile(filepath.Join(hd, "hive.conf"), []byte(conf), 0o644)
		cfg, _ := config.LoadEnv(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
		err := RunHC(t.Context(), Options{Home: b.home, HCDir: swarm, Exe: b.hive,
			Completion: map[string][]byte{"bash": nil, "zsh": nil}, Plugins: plugin.Load(cfg, nil, "hc-hive"),
			Systemctl: filepath.Join(b.bin, "systemctl"), Zsh: filepath.Join(b.bin, "no-zsh"),
			Getenv: func(k string) string { return env[k] }, Out: &b.out, Err: &b.err})
		if err != nil {
			t.Fatalf("%v\n%s", err, b.err.String())
		}
	}
	exists := func(n string) bool { _, err := os.Lstat(filepath.Join(dir, n)); return err == nil }
	const on = "HIVE_PLUGINS=echo\nHIVE_JOB_ECHO_SLEEPY_CALENDAR=hourly; *-*-* 12:00\n"

	for _, c := range []struct{ path, state string }{{"/home/somebody/.config/systemd/user", "running"}, {dir, "offline"}} {
		unitPath, state = c.path, c.state
		install(on)
		if exists("hc-hive-echo-sleepy.timer") || strings.Contains(b.log(), "able --now") {
			t.Errorf("units installed for a manager that is %s and reads %s:\n%s", c.state, c.path, b.log())
		}
		if !strings.Contains(b.err.String(), b.home+"/.local/bin/hc-hive plugin run echo sleepy") {
			t.Errorf("no word on what to schedule by hand:\n%s", b.err.String())
		}
	}

	unitPath, state = dir, "running"
	install(on)
	svc := b.read(units + "hc-hive-echo-sleepy.service")
	for _, want := range []string{"ExecStart=%h/.local/bin/hc-hive plugin run echo sleepy\n", `Environment="HIVE_DIR=%h/.hc-hive"` + "\n"} {
		if !strings.Contains(svc, want) {
			t.Errorf("the service lacks %q:\n%s", want, svc)
		}
	}
	if tmr := b.read(units + "hc-hive-echo-sleepy.timer"); !strings.Contains(tmr, "OnCalendar=hourly\nOnCalendar=*-*-* 12:00\n") {
		t.Errorf("timer:\n%s", tmr)
	}
	if !strings.Contains(b.log(), "enable --now hc-hive-echo-sleepy.timer") || strings.Contains(b.log(), "enable --now hc-hive-echo-tick.timer") {
		t.Errorf("systemctl log:\n%s", b.log())
	}
	first := b.snapshot()
	install(on)
	second := b.snapshot()
	for f, s := range first {
		if strings.Contains(f, "/systemd/") && second[f] != s {
			t.Errorf("a second install changed %s", f)
		}
	}
	if strings.Contains(b.log(), "daemon-reload") {
		t.Errorf("a second install reloaded systemd:\n%s", b.log())
	}

	os.Rename(echo, echo+".off")
	install(on)
	if !exists("hc-hive-echo-sleepy.timer") || strings.Contains(b.log(), "disable") {
		t.Errorf("a plugin that does not load lost its timers:\n%s", b.log())
	}
	os.Rename(echo+".off", echo)

	install("")
	for _, n := range []string{"hc-hive-echo-sleepy.timer", "hc-hive-echo-sleepy.service", "hc-hive-echo-tick.service"} {
		if exists(n) {
			t.Errorf("%s stayed after the plugin was disabled", n)
		}
	}
	if !strings.Contains(b.log(), "disable --now hc-hive-echo-sleepy.timer") || !strings.Contains(b.log(), "daemon-reload") {
		t.Errorf("systemctl log:\n%s", b.log())
	}
	for n, text := range theirs {
		if got := b.read(units + n); got != text {
			t.Errorf("%s, not hc-hive's, is now %q", n, got)
		}
	}
	if !exists("hc-hive-clean.timer") || !strings.HasSuffix(b.read(units+"hc-hive-clean.service"), "ExecStart=%h/.local/bin/hc-hive clean --timer\n") {
		t.Errorf("no clean timer:\n%s", b.log())
	}
	if strings.Contains(b.log(), "able --now hive-") || strings.Contains(b.log(), "able --now hc-hive-own") {
		t.Errorf("a foreign timer was switched:\n%s", b.log())
	}

	// The timers run against the swarm of the install.
	swarm = filepath.Join(filepath.Dir(b.home), "swarm 100%")
	install("")
	if want := `Environment="HIVE_DIR=` + strings.ReplaceAll(swarm, "%", "%%") + `"` + "\n"; !strings.Contains(b.read(units+"hc-hive-clean.service"), want) {
		t.Errorf("no %q in\n%s", want, b.read(units+"hc-hive-clean.service"))
	}
}
