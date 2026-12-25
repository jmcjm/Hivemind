package config

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func TestParse(t *testing.T) {
	conf := "# comment\n" +
		"HIVE_CLEAN_REPORT_DAYS=30\n" +
		"  HIVE_DISK_PATH=\"/srv/data\"   \n" +
		"HIVE_MODEL='sonnet'\r\n" +
		"HIVE_CLEAN_WORKTREES=~/wt\n" +
		"HIVE_GATE_CAPACITY= 3\n" +
		"HIVE_CLEAN_REPORT_DAYS=99\n" +
		"HIVE_DIR=/elsewhere\n" +
		"HIVE_FRONT=web\n" +
		"HIVE_DRONE=x\n" +
		"export HIVE_X=1\n" +
		"hive_lower=1\n" +
		"HIVE_EMPTY=\n" +
		"HIVE_Q=\"\n" +
		"OTHER=1\n"
	got := Parse([]byte(conf), "/home/u")
	want := map[string]string{
		"HIVE_CLEAN_REPORT_DAYS": "30",         // the first line for a key wins
		"HIVE_DISK_PATH":         "/srv/data",  // leading blanks and trailing whitespace go, quotes stripped
		"HIVE_MODEL":             "sonnet",     // CR is whitespace
		"HIVE_CLEAN_WORKTREES":   "/home/u/wt", // ~/ expanded
		"HIVE_GATE_CAPACITY":     " 3",         // a blank after '=' stays, as in bash
		"HIVE_EMPTY":             "",
		"HIVE_Q":                 "\"", // a lone quote is not a quoted value
	}
	if !maps.Equal(got, want) {
		t.Errorf("Parse:\n got %q\nwant %q", got, want)
	}
}

func TestEnvWinsAndWholeNumbers(t *testing.T) {
	dir := t.TempDir()
	conf := "HIVE_A=10\nHIVE_B=20\nHIVE_C=5m\nHIVE_D=090\nHIVE_E=-1\nHIVE_F=99999999999999999999999\n"
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(conf), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"HIVE_DIR": dir, "HOME": "/home/u", "HIVE_A": "7", "HIVE_B": ""}
	c, err := LoadEnv(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	var warn bytes.Buffer
	c.Warn = &warn
	cases := []struct {
		key  string
		get  func(string, int) int
		want int
	}{
		{"HIVE_A", c.Secs, 7},    // the environment wins
		{"HIVE_B", c.Secs, 1},    // set but empty in the environment: wins, and empty means the default
		{"HIVE_C", c.Secs, 1},    // not digits
		{"HIVE_D", c.Days, 90},   // decimal, not octal
		{"HIVE_E", c.Int, 1},     // a sign is not a whole number
		{"HIVE_F", c.Secs, 1},    // overflow
		{"HIVE_NONE", c.Secs, 1}, // unset: silent default
	}
	for _, tc := range cases {
		if got := tc.get(tc.key, 1); got != tc.want {
			t.Errorf("%s = %d, want %d", tc.key, got, tc.want)
		}
	}
	wantWarn := "hc-hive: HIVE_C='5m' is not a whole number of seconds — using 1\n" +
		"hc-hive: HIVE_E='-1' is not a whole number — using 1\n" +
		"hc-hive: HIVE_F='99999999999999999999999' is not a whole number of seconds — using 1\n"
	if warn.String() != wantWarn {
		t.Errorf("warnings:\n%s\nwant:\n%s", warn.String(), wantWarn)
	}
	if got := c.String("HIVE_B", "def"); got != "def" {
		t.Errorf("String(HIVE_B) = %q, want the default", got)
	}
	if v, ok := c.Get("HIVE_B"); !ok || v != "" {
		t.Errorf("Get(HIVE_B) = %q, %v; the empty environment value must win", v, ok)
	}
	if _, ok := c.Env("HIVE_C"); ok {
		t.Error("Env must not read hive.conf")
	}
}

func TestDefaultDir(t *testing.T) {
	env := map[string]string{"HOME": t.TempDir(), "HIVE_DIR": ""}
	c, err := LoadEnv(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(env["HOME"], ".hc-hive"); c.Dir != want {
		t.Errorf("Dir = %q, want %q", c.Dir, want)
	}
}
