package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The test binary runs as hc-hive itself when HC_HIVE_TEST_MAIN is set.
func TestMain(m *testing.M) {
	if os.Getenv("HC_HIVE_TEST_MAIN") == "1" {
		os.Exit(run(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// A brief is refused before anything changes, as today's hive refuses it: without boundaries,
// or naming a block that does not exist; so is a drone name hc would refuse as a terminal name.
// The brief is a file, or its own text. Refusals come before the core is asked anything, so
// these run with no core at all.
func TestTaskRefusesBriefs(t *testing.T) {
	cases := []struct {
		name, brief, env string
		drone, arg       string // default d1, and the brief's file
		code             int
		stderr           string
	}{
		{"no boundaries", "# Brief\nDo the thing.\n", "", "", "", 1,
			"brief has no boundaries — add a line 'Rules: <blocks>' (blocks in RULES: repo sandbox ) or a '## Boundaries' section (HIVE_NO_RULES=1 to skip on purpose)"},
		{"a context limit of nothing", "# Brief\nRules: repo\nContext: 0k\nDo it.\n", "", "", "", 1, "brief refused: 'Context: 0k'"},
		{"unknown block", "# Brief\nRules: repo nosuch\nDo the thing.\n", "", "", "", 1, "brief refused: "},
		{"boundaries section passes the check", "# Brief\n## Boundaries\n- none\nDo it.\n", "", "", "", 1, "no coordinator: start one with hc-hive coord-start"},
		{"named blocks pass the check", "# Brief\nRules: repo\nDo it.\n", "", "", "", 1, "no coordinator: start one with hc-hive coord-start"},
		{"HIVE_NO_RULES=1 skips it on purpose", "# Brief\nDo it.\n", "HIVE_NO_RULES=1", "", "", 1, "no coordinator: start one with hc-hive coord-start"},
		{"a brief given as text", "", "", "", "# Brief\nRules: repo\nDo it.\n", 1, "no coordinator: start one with hc-hive coord-start"},
		{"a mistyped path is not a brief", "", "HIVE_NO_RULES=1", "", "breif.md", 1, "cannot read the brief: breif.md is not a file"},
		{"a name shaped like an hc terminal id", "# Brief\nRules: repo\nDo it.\n", "", "t1", "", 1, `invalid drone name "t1": hc refuses names shaped like its terminal ids`},
		{"an id shape with consonants", "# Brief\nRules: repo\nDo it.\n", "", "t2b", "", 1, `invalid drone name "t2b"`},
		{"hc takes t3po", "# Brief\nRules: repo\nDo it.\n", "", "t3po", "", 1, "no coordinator: start one with hc-hive coord-start"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			rules := filepath.Join(home, ".herdr-hive", "rules")
			os.MkdirAll(rules, 0o777)
			for _, b := range []string{"repo", "sandbox"} {
				os.WriteFile(filepath.Join(rules, b+".md"), []byte("- "+b+" rule\n"), 0o666)
			}
			src := filepath.Join(home, "brief.md")
			os.WriteFile(src, []byte(c.brief), 0o666)
			drone, arg := c.drone, c.arg
			if drone == "" {
				drone = "d1"
			}
			if arg == "" {
				arg = src
			}
			cmd := exec.Command(os.Args[0], "task", drone, arg)
			cmd.Env = []string{"HC_HIVE_TEST_MAIN=1", "HOME=" + home, "PATH=/usr/bin:/bin",
				"HC_SOCKET=" + filepath.Join(home, "no-core.sock")}
			if c.env != "" {
				cmd.Env = append(cmd.Env, c.env)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err := cmd.Run()
			code := 0
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			}
			got := strings.ReplaceAll(stderr.String(), rules, "RULES")
			if code != c.code || !strings.Contains(got, c.stderr) {
				t.Fatalf("exit %d, stderr %q; want exit %d with %q", code, got, c.code, c.stderr)
			}
			if _, err := os.Stat(filepath.Join(home, ".hc-hive", "drones", drone)); err == nil {
				t.Fatalf("a refused task left drones/%s behind", drone)
			}
		})
	}
}

// The vocabulary of the boundary blocks (HIVE_RULES_KEYWORDS, _FILE_PREFIXES, _COMMON) comes with
// the blocks: from the shared hive.conf while they are read from the shared directory, unless the
// environment or hc-hive's own hive.conf has the key. No other shared setting reaches hc-hive.
func TestTaskSharedVocabulary(t *testing.T) {
	const brief, prefix = "Rules: repo\n", "HIVE_RULES_FILE_PREFIXES="
	const noCoord = "no coordinator: start one with hc-hive coord-start"
	cases := []struct {
		name, brief      string
		shared, own, env string // the shared hive.conf, hc-hive's own, one variable (HOME expanded)
		out              string
	}{
		{"the shared prefix finds the block", brief, prefix + "shared-,", "", "", "from common.md shared-repo.md\n"},
		{"all three keys are shared", "Granice: repo\n",
			prefix + "shared-\nHIVE_RULES_KEYWORDS=Granice:Granice\nHIVE_RULES_COMMON=shared-all", "", "", "from shared-all.md shared-repo.md\n"},
		{"its own hive.conf wins", brief, prefix + "shared-", prefix + "own-", "", "from common.md own-repo.md\n"},
		{"an empty key of its own is the default", brief, prefix + "shared-", prefix, "", "from common.md repo.md\n"},
		{"the environment wins over both", brief, prefix + "shared-", prefix + "own-", prefix + "env-", "from common.md env-repo.md\n"},
		{"the default without any", brief, "", "", "", "from common.md repo.md\n"},
		{"blocks elsewhere keep their own vocabulary", brief, prefix + "shared-", "", "HIVE_RULES_DIR=$HOME/blocks", "from common.md repo.md\n"},
		{"HIVE_RULES_DIR naming the shared blocks", brief, prefix + "shared-", "", "HIVE_RULES_DIR=$HOME/.herdr-hive/rules/", "from common.md shared-repo.md\n"},
		{"no other shared setting", "Do it.\n", "HIVE_NO_RULES=1", "", "", "brief has no boundaries"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			write := func(path, text string) {
				path = filepath.Join(home, path)
				if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o666); err != nil {
					t.Fatal(err)
				}
			}
			for _, dir := range []string{".herdr-hive/rules/", "blocks/"} {
				for _, b := range []string{"common", "shared-all", "repo", "shared-repo", "own-repo", "env-repo"} {
					write(dir+b+".md", "- "+b+"\n")
				}
			}
			write(".herdr-hive/hive.conf", c.shared+"\n")
			write(".hc-hive/hive.conf", c.own+"\n")
			write("brief.md", c.brief)
			cmd := exec.Command(os.Args[0], "task", "d1", filepath.Join(home, "brief.md"))
			cmd.Env = []string{"HC_HIVE_TEST_MAIN=1", "HOME=" + home, "PATH=/usr/bin:/bin",
				"HC_SOCKET=" + filepath.Join(home, "no-core.sock")}
			if c.env != "" {
				cmd.Env = append(cmd.Env, strings.ReplaceAll(c.env, "$HOME", home))
			}
			out, _ := cmd.CombinedOutput() // it always ends in a refusal: there is no core
			if !strings.Contains(string(out), c.out) || strings.HasPrefix(c.out, "from ") && !strings.Contains(string(out), noCoord) {
				t.Fatalf("output %q; want %q", out, c.out)
			}
		})
	}
}

// --remote-control's value is optional, so "--remote-control NAME" would leave NAME as an extra
// argument that reaches claude as a prompt; it is refused before the core is asked anything.
func TestRemoteControlNameNeedsEquals(t *testing.T) {
	for _, args := range [][]string{
		{"task", "d1", "brief.md", "--remote-control", "foo"},
		{"coord-start", "--remote-control", "foo"},
	} {
		home := t.TempDir()
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = []string{"HC_HIVE_TEST_MAIN=1", "HOME=" + home, "PATH=/usr/bin:/bin",
			"HC_SOCKET=" + filepath.Join(home, "no-core.sock")}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		ee, ok := err.(*exec.ExitError)
		if !ok || ee.ExitCode() != 2 || !strings.Contains(stderr.String(), "--remote-control=NAME") {
			t.Fatalf("%v: %v, stderr %q; want exit 2 naming --remote-control=NAME", args, err, stderr.String())
		}
	}
}

// Tab completion, asked the way the generated scripts ask it ('hc-hive __complete <words>'), and
// once through a real Tab in a zsh that loaded the script of 'hc-hive completion zsh'. Drones,
// fronts and accounts come from the files; there is no core, and a Tab creates nothing.
func TestCompletion(t *testing.T) {
	home := t.TempDir()
	for _, f := range []string{
		".hc-hive/drones/kafka/meta.json",
		".hc-hive/drones/kestrel/meta.json",
		".hc-hive/drones/unborn/brief.md", // no meta.json: not a drone
		".hc-hive/fronts/ops/drones/owl/meta.json",
		".claude-alt/.credentials.json",
		"work/brief-one.md",
	} {
		os.MkdirAll(filepath.Join(home, filepath.Dir(f)), 0o777)
		os.WriteFile(filepath.Join(home, f), []byte("{}\n"), 0o666)
	}
	os.MkdirAll(filepath.Join(home, ".herdr-hive"), 0o777)
	os.WriteFile(filepath.Join(home, ".herdr-hive", "accounts.conf"), []byte("account work max20\n"), 0o666)
	env := []string{"HC_HIVE_TEST_MAIN=1", "HOME=" + home, "PATH=/usr/bin:/bin",
		"HC_SOCKET=" + filepath.Join(home, "no-core.sock")}

	// tree is every path under HIVE_DIR with its mode, size and modification time.
	tree := func() string {
		var b strings.Builder
		filepath.Walk(filepath.Join(home, ".hc-hive"), func(p string, fi os.FileInfo, err error) error {
			if err == nil {
				fmt.Fprintf(&b, "%s %v %d %d\n", p, fi.Mode(), fi.Size(), fi.ModTime().UnixNano())
			}
			return nil
		})
		return b.String()
	}
	before := tree()

	// tab returns the candidates and cobra's directive (0 completes file names, 4 does not).
	tab := func(t *testing.T, extra string, line ...string) (string, string) {
		cmd := exec.Command(os.Args[0], append([]string{"__complete"}, line...)...)
		cmd.Env = env
		if extra != "" {
			cmd.Env = append(cmd.Env, extra)
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("__complete %q: %v", line, err)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		var ws []string
		for _, l := range lines[:len(lines)-1] {
			w, _, _ := strings.Cut(l, "\t")
			ws = append(ws, w)
		}
		return strings.Join(ws, " "), lines[len(lines)-1]
	}
	cases := []struct {
		name, env string
		line      []string
		want      string
		directive string // default ":4"
	}{
		{name: "commands", line: []string{"c"}, want: "clean completion coord-start"},
		{name: "accounts --refresh takes accounts", line: []string{"accounts", "--refresh", ""}, want: "alt default work"},
		{name: "accounts takes none without it", line: []string{"accounts", ""}, want: ""},
		{name: "task: a drone of the default front", line: []string{"task", ""}, want: "kafka kestrel"},
		{name: "task: then the brief file", line: []string{"task", "kafka", ""}, want: "", directive: ":0"},
		{name: "--front before the command", line: []string{"--front", "ops", "task", ""}, want: "owl"},
		{name: "--front after the command", line: []string{"task", "--front", "ops", ""}, want: "owl"},
		{name: "HIVE_FRONT", env: "HIVE_FRONT=ops", line: []string{"task", ""}, want: "owl"},
		{name: "a missing front has no drones", line: []string{"--front", "gone", "task", ""}, want: ""},
		{name: "fronts for --front", line: []string{"--front", ""}, want: "default ops"},
		{name: "send targets", line: []string{"send", ""}, want: "coord all kafka kestrel ops:coord"},
		{name: "send targets in a front", line: []string{"--front", "ops", "send", ""}, want: "coord all owl default:coord"},
		{name: "send: the subject is free text", line: []string{"send", "coord", ""}, want: ""},
		{name: "accounts", line: []string{"task", "kafka", "b.md", "--account", ""}, want: "alt default work"},
		{name: "--cwd is a directory", line: []string{"task", "--cwd", ""}, want: "", directive: ":16"},
		{name: "flags", line: []string{"task", "--"}, want: "--front --account --cwd --engine --force --help --model --on --remote-control"},
		{name: "gate", line: []string{"gate", ""}, want: "enter release status queue force-release"},
		{name: "gate queue", line: []string{"gate", "queue", ""}, want: "list set pop clear"},
		{name: "gate queue set", line: []string{"gate", "queue", "set", "kafka", ""}, want: "kafka kestrel"},
		{name: "gate force-release", line: []string{"gate", "force-release", ""}, want: "kafka kestrel"},
		{name: "plugin", line: []string{"plugin", ""}, want: "run"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.directive == "" {
				c.directive = ":4"
			}
			if got, dir := tab(t, c.env, c.line...); got != c.want || dir != c.directive {
				t.Errorf("Tab after %q: %q %s, want %q %s", c.line, got, dir, c.want, c.directive)
			}
		})
	}
	if after := tree(); after != before {
		t.Errorf("completion changed HIVE_DIR:\nbefore:\n%safter:\n%s", before, after)
	}

	t.Run("a real Tab in zsh", func(t *testing.T) {
		zsh, err := exec.LookPath("zsh")
		if err != nil {
			t.Skip("zsh is not installed")
		}
		self, _ := filepath.Abs(os.Args[0])
		bin, fpath := filepath.Join(home, "bin"), filepath.Join(home, "fpath")
		os.MkdirAll(bin, 0o777)
		os.MkdirAll(fpath, 0o777)
		os.WriteFile(filepath.Join(bin, "hc-hive"), []byte("#!/bin/sh\nHC_HIVE_TEST_MAIN=1 exec '"+self+"' \"$@\"\n"), 0o777)
		zenv := append(os.Environ(), "HOME="+home, "PATH="+bin+":"+os.Getenv("PATH"), "HIVE_DIR=", "HIVE_FRONT=", "HIVE_SHARED_DIR=")
		gen := exec.Command(filepath.Join(bin, "hc-hive"), "completion", "zsh")
		gen.Env = zenv
		script, err := gen.Output()
		if err != nil {
			t.Fatalf("hc-hive completion zsh: %v", err)
		}
		os.WriteFile(filepath.Join(fpath, "_hc-hive"), script, 0o666)
		tabZsh, _ := filepath.Abs("../../tests/completion/tab.zsh")
		for line, want := range map[string]string{
			"hc-hive ta":                 "hc-hive task",
			"hc-hive task kaf":           "hc-hive task kafka",
			"hc-hive --front ops task ":  "hc-hive --front ops task owl",
			"hc-hive task kafka bri":     "hc-hive task kafka brief-one.md",
			"hc-hive task kafka b --acc": "hc-hive task kafka b --account",
		} {
			cmd := exec.Command("timeout", "20", zsh, "-f", tabZsh, fpath, line)
			cmd.Env = zenv
			cmd.Dir = filepath.Join(home, "work")
			out, _ := cmd.CombinedOutput()
			if !strings.Contains(string(out), "BUF:"+want+":END") {
				t.Errorf("%q + Tab: want %q, the terminal showed:\n%s", line, want, out)
			}
		}
	})
}

// A letter the coordinator was told of and did not read is told again after HIVE_MAIL_REMIND; one
// that wakes nobody is not counted.
func TestEarRemindsOfUnreadMail(t *testing.T) {
	home := t.TempDir()
	box := filepath.Join(home, ".hc-hive", "mail", "coord")
	os.MkdirAll(box, 0o777)
	old := time.Now().Add(-20 * time.Minute)
	for name, l := range map[string]string{
		"1-d1.json": `{"from": "d1", "to": "coord", "kind": "msg", "subject": "a question", "body": "x"}`,
		"2-d2.json": `{"from": "d2", "to": "coord", "kind": "done", "subject": "turn ended (report: no report)", "body": ""}`,
		".ear.told": "1-d1.json\n2-d2.json\n",
	} {
		os.WriteFile(filepath.Join(box, name), []byte(l), 0o666)
		os.Chtimes(filepath.Join(box, name), old, old)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "hook", "coord-ear")
	cmd.Env = []string{"HC_HIVE_TEST_MAIN=1", "HOME=" + home, "PATH=/usr/bin:/bin", "HC_HIVE_ROLE=coordinator",
		"HC_SOCKET=" + filepath.Join(home, "no-core.sock")}
	cmd.Stdin = strings.NewReader("{}")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Run()
	if want := "HIVE-MAIL reminder: 1 unread, oldest 20 min — run: hc-hive inbox\n"; cmd.ProcessState.ExitCode() != 2 || stderr.String() != want {
		t.Fatalf("exit %d, stderr %q; want exit 2 and %q", cmd.ProcessState.ExitCode(), stderr.String(), want)
	}
	if fi, err := os.Stat(filepath.Join(box, ".ear.told")); err != nil || time.Since(fi.ModTime()) > time.Minute {
		t.Error("the period does not start again after a reminder")
	}

	// HIVE_MAIL_REMIND=0 is off: the ear goes on listening.
	os.Chtimes(filepath.Join(box, ".ear.told"), old, old)
	quiet, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	off := exec.CommandContext(quiet, os.Args[0], "hook", "coord-ear")
	off.Env, off.Stdin, off.Stderr = append(cmd.Env, "HIVE_MAIL_REMIND=0"), strings.NewReader("{}"), &stderr
	if off.Run(); off.ProcessState.ExitCode() != -1 {
		t.Errorf("HIVE_MAIL_REMIND=0: exit %d, stderr %q; want it killed while it listens", off.ProcessState.ExitCode(), stderr.String())
	}
}
