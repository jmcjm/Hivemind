package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
