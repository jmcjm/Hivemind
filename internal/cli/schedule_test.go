package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// scheduleEnv lays out the swarm, a fake systemctl that logs its arguments and answers `show`,
// and a user unit directory. It returns the systemctl log, the unit directory and the job's
// working directory.
func scheduleEnv(t *testing.T) (log, units, work string) {
	t.Helper()
	swarm(t)
	bin := t.TempDir()
	log = filepath.Join(bin, "systemctl.log")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\n" +
		"case \"$*\" in *show*) echo 'Sun 2026-12-20 07:00:00 UTC' ;; esac\n"
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HIVE_SYSTEMCTL", filepath.Join(bin, "systemctl"))
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	work = t.TempDir()
	return log, filepath.Join(cfgHome, "systemd", "user"), work
}

func coordLetters(t *testing.T, front string) []string {
	t.Helper()
	box := filepath.Join(os.Getenv("HIVE_DIR"), "fronts", front, "mail", "coord")
	entries, _ := os.ReadDir(box)
	var out []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			b, _ := os.ReadFile(filepath.Join(box, e.Name()))
			out = append(out, string(b))
		}
	}
	return out
}

func TestScheduleMailsOnlyFindingsAndEndsWithAFinalLetter(t *testing.T) {
	log, units, work := scheduleEnv(t)
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(work, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("out.txt", "")
	write("rc.txt", "0")
	cmd := []string{"sh", "-c", `cat out.txt; exit "$(cat rc.txt)"`}

	if code, _, errs := run(t, append([]string{"--front", "web", "schedule", "add", "obs", "--on", "daily", "--cwd", work, "--mail-exit", "3"}, "true")...); code != 1 || !strings.Contains(errs, "after --") {
		t.Fatalf("add without --: exit %d, %s", code, errs)
	}
	code, out, errs := run(t, append([]string{"--front", "web", "schedule", "add", "obs", "--on", "daily", "--cwd", work, "--until", "2999-01-01", "--mail-exit", "3", "--"}, cmd...)...)
	if code != 0 {
		t.Fatalf("add: exit %d, %s", code, errs)
	}
	if !strings.Contains(out, "schedule: obs on 'daily', until 2999-01-01 in "+work+", mails coord of front web as obs") {
		t.Errorf("add said: %s", out)
	}
	timer, _ := os.ReadFile(filepath.Join(units, "hive-schedule-obs.timer"))
	service, _ := os.ReadFile(filepath.Join(units, "hive-schedule-obs.service"))
	if !strings.Contains(string(timer), "OnCalendar=daily\n") || !strings.Contains(string(service), `" schedule run obs`) {
		t.Errorf("units:\n%s\n%s", timer, service)
	}
	if l, _ := os.ReadFile(log); !strings.Contains(string(l), "--user enable --now hive-schedule-obs.timer") {
		t.Errorf("systemctl calls: %s", l)
	}
	if code, _, _ := run(t, append([]string{"schedule", "add", "obs", "--on", "daily", "--"}, cmd...)...); code != 1 {
		t.Error("a second job of the same name was accepted")
	}

	// Nothing found: no letter.
	if code, _, errs := run(t, "schedule", "run", "obs"); code != 0 {
		t.Fatalf("run: exit %d, %s", code, errs)
	}
	if n := len(coordLetters(t, "web")); n != 0 {
		t.Fatalf("a run that found nothing mailed %d letter(s)", n)
	}
	// Output: the first non-blank line is the subject, the rest the body.
	write("out.txt", "  \nFound 2 new rows\ndetail a\n")
	run(t, "schedule", "run", "obs")
	ls := coordLetters(t, "web")
	if len(ls) != 1 || !strings.Contains(ls[0], `"subject": "Found 2 new rows"`) || !strings.Contains(ls[0], `"body": "detail a"`) ||
		!strings.Contains(ls[0], `"from": "obs"`) {
		t.Fatalf("letters: %v", ls)
	}
	// A chosen exit code mails without output.
	write("out.txt", "")
	write("rc.txt", "3")
	run(t, "schedule", "run", "obs")
	if ls = coordLetters(t, "web"); len(ls) != 2 || !strings.Contains(strings.Join(ls, ""), `"subject": "schedule obs: exit 3"`) {
		t.Fatalf("letters: %v", ls)
	}
	// Another exit code without output does not.
	write("rc.txt", "1")
	run(t, "schedule", "run", "obs")
	if n := len(coordLetters(t, "web")); n != 2 {
		t.Fatalf("exit 1 without output mailed: %d letters", n)
	}
	// A letter that cannot be delivered fails the run, so the journal shows it.
	write("out.txt", "something\n")
	box := filepath.Join(os.Getenv("HIVE_DIR"), "fronts", "web", "mail", "coord")
	os.Chmod(box, 0o555)
	code, _, errs = run(t, "schedule", "run", "obs")
	os.Chmod(box, 0o755)
	if code != 1 || !strings.Contains(errs, "not delivered") {
		t.Errorf("undeliverable letter: exit %d, %s", code, errs)
	}

	code, out, _ = run(t, "schedule", "list")
	if code != 0 || !strings.Contains(out, "obs") || !strings.Contains(out, "web") || !strings.Contains(out, "2999-01-01") ||
		!strings.Contains(out, "exit 1") || !strings.Contains(out, "Sun 2026-12-20 07:00:00 UTC") {
		t.Errorf("list:\n%s", out)
	}

	// Past its end date: one final letter, the timer disabled, then silence.
	if code, _, errs := run(t, append([]string{"--front", "web", "schedule", "add", "old", "--on", "daily", "--cwd", work, "--until", "2020-01-01", "--"}, cmd...)...); code != 0 {
		t.Fatalf("add old: %s", errs)
	}
	run(t, "schedule", "run", "old")
	run(t, "schedule", "run", "old")
	ended := 0
	for _, l := range coordLetters(t, "web") {
		if strings.Contains(l, `"subject": "schedule old: ended (until 2020-01-01)"`) {
			ended++
		}
		if strings.Contains(l, `"from": "old"`) && !strings.Contains(l, "ended") {
			t.Errorf("a job past its end date ran its command: %s", l)
		}
	}
	if ended != 1 {
		t.Errorf("%d final letters, want 1", ended)
	}
	if l, _ := os.ReadFile(log); !strings.Contains(string(l), "--user disable --now hive-schedule-old.timer") {
		t.Errorf("the ended job's timer was not disabled: %s", l)
	}
	if _, out, _ := run(t, "schedule", "list"); !strings.Contains(out, "ended") {
		t.Errorf("list does not show the end:\n%s", out)
	}

	if code, out, errs := run(t, "schedule", "rm", "obs"); code != 0 || !strings.Contains(out, "schedule: obs removed") {
		t.Fatalf("rm: exit %d, %s%s", code, out, errs)
	}
	for _, p := range []string{filepath.Join(units, "hive-schedule-obs.timer"), filepath.Join(units, "hive-schedule-obs.service"),
		filepath.Join(os.Getenv("HIVE_DIR"), "schedule", "obs")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s left after rm", p)
		}
	}
	if code, _, _ := run(t, "schedule", "rm", "obs"); code != 1 {
		t.Error("rm of a missing job succeeded")
	}
}
