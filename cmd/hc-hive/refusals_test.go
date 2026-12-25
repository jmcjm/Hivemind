package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// at runs hc-hive in home, where no core answers, with env ("A=1|B=2") on top; a file of home is its stdout when
// out names one.
func at(t *testing.T, home, env string, out *os.File, args ...string) (code int, said string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append([]string{"HC_HIVE_TEST_MAIN=1", "HOME=" + home, "PATH=" + home + "/bin:/usr/bin:/bin",
		"HC_SOCKET=" + filepath.Join(home, "no-core.sock")}, strings.Split(env, "|")...)
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	if out != nil {
		cmd.Stdout = out
	}
	cmd.Run()
	return cmd.ProcessState.ExitCode(), b.String()
}

// What would fail a new drone's agent is refused before anything starts, and what only may go wrong is said. A task
// that passes ends here at the missing coordinator.
func TestTaskChecksTheAgent(t *testing.T) {
	const passed = "no coordinator: start one with hc-hive coord-start"
	for _, c := range []struct{ name, engine, version, env, says string }{
		{"codex too old", "codex", "0.178.9", "", "codex 0.178.9 is too old for a drone"},
		{"codex not verified", "codex", "0.180.0", "", "codex 0.180.0 is newer than the versions hc-hive was verified on (up to 0.179.x)"},
		{"codex not verified, on purpose", "codex", "0.180.0", "HIVE_CODEX_VERSION_OK=1", passed},
		{"codex with a Claude model", "codex", "0.179.1", "HIVE_CODEX_MODEL=opus", "a Claude model"},
		{"codex keeps its subagents", "codex", "0.179.1", "HIVE_DRONE_DISALLOWED_TOOLS=PushNotification,Agent", "codex cannot take 'Agent' away"},
		{"codex has no push to take away", "codex", "0.179.1", "HIVE_DRONE_DISALLOWED_TOOLS=PushNotification", passed},
		{"codex without the owner's rules", "codex", "0.179.1", "HIVE_CODEX_RULES=/nosuch.md", "warning — the owner's rules file /nosuch.md is not there"},
		{"opencode missing", "opencode", "", "", "opencode is not on PATH"},
		{"opencode too old", "opencode", "2.5.0", "", "opencode 2.5.0 is too old for a drone"},
		{"opencode not verified", "opencode", "2.6.0", "", "warning — opencode 2.6.0 is newer than the 2.5 line"},
		{"opencode verified", "opencode", "2.5.9", "", passed},
		{"opencode with a tool it does not know", "opencode", "2.5.1", "HIVE_DRONE_DISALLOWED_TOOLS=Nosuch", "opencode has no tool 'Nosuch'"},
		{"rules that name no file", "opencode", "2.5.1", "HIVE_OPENCODE_RULES=,", "HIVE_OPENCODE_RULES names no file"},
		{"an effort Claude Code does not know", "claude", "", "HIVE_EFFORT=turbo", "HIVE_EFFORT='turbo' is not a reasoning effort"},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			os.MkdirAll(filepath.Join(home, "bin"), 0o755)
			if c.version != "" {
				os.WriteFile(filepath.Join(home, "bin", c.engine), []byte("#!/bin/sh\necho "+c.version+" --dangerously-bypass-hook-trust\n"), 0o755)
			}
			env := "HIVE_NO_RULES=1|HIVE_OPENCODE_MODEL=p/m|" + c.env
			code, said := at(t, home, env, nil, "task", "d1", "do the thing", "--engine", c.engine)
			if code != 1 || !strings.Contains(said, c.says) || strings.Contains(c.says, "warning") && !strings.Contains(said, passed) {
				t.Errorf("exit %d, %q; want %q", code, said, c.says)
			}
			if _, err := os.Stat(filepath.Join(home, ".hc-hive", "drones", "d1")); err == nil {
				t.Error("it left drones/d1 behind")
			}
		})
	}
}

// A drone's name becomes a path: none that leaves the directory it belongs in is taken.
func TestNamesStayInTheirDirectory(t *testing.T) {
	home := t.TempDir()
	hive := filepath.Join(home, ".hc-hive")
	os.MkdirAll(filepath.Join(hive, "fronts/web/drones"), 0o755)
	os.MkdirAll(filepath.Join(hive, "rules"), 0o755)
	os.WriteFile(filepath.Join(hive, "rules/meta.json"), []byte("{}"), 0o644)
	for _, args := range [][]string{
		{"send", "../rules", "x"}, {"send", "web:../../../rules", "x"}, {"send", "..", "x"}, {"task", "../rules", "do it"}, {"task", "..", "do it"},
		{"task", "coord", "do it"}, {"task", "all", "do it"}, {"revive", "../rules"}, {"move", "../rules", "web"}, {"rename", "../rules", "d1"},
	} {
		if code, said := at(t, home, "HIVE_NO_RULES=1", nil, args...); code != 1 || strings.Contains(said, "no coordinator") {
			t.Errorf("%q: exit %d, %q", args, code, said)
		}
	}
	if es, _ := os.ReadDir(filepath.Join(hive, "rules")); len(es) != 1 {
		t.Errorf("rules/ now holds %v", es)
	}
}

// An inbox nobody could see consumes nothing, and one that shows a letter it cannot read says where it went.
func TestInboxKeepsWhatItCouldNotShow(t *testing.T) {
	home := t.TempDir()
	box := filepath.Join(home, ".hc-hive/mail/coord")
	os.MkdirAll(box, 0o755)
	os.WriteFile(filepath.Join(box, "1-d1.json"), []byte("not a letter"), 0o644)
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Skip(err)
	}
	defer full.Close()
	if code, said := at(t, home, "", full, "inbox"); code != 1 || !strings.Contains(said, "cannot write the listing") {
		t.Errorf("on a full disk: exit %d, %q", code, said)
	}
	if _, err := os.Stat(filepath.Join(box, "1-d1.json")); err != nil {
		t.Fatal("the letter is gone")
	}
	archived := filepath.Join(home, ".hc-hive/mail/.archive/1-d1.json")
	if code, said := at(t, home, "", nil, "inbox"); code != 0 || !strings.Contains(said, archived) {
		t.Errorf("exit %d, %q; want %s", code, said, archived)
	}
	if _, err := os.Stat(archived); err != nil {
		t.Error(err)
	}
}

// Settings that cannot be read may ask for a longer retention: clean then removes nothing.
func TestCleanWithoutItsSettings(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".hc-hive/hive.conf"), 0o755)
	if _, said := at(t, home, "", nil, "clean", "--apply"); !strings.Contains(said, "hive.conf could not be read") || !strings.Contains(said, "only listing") {
		t.Errorf("%q", said)
	}
}
