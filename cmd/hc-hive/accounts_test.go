package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// codex accounts in accounts.conf, measured over the stand-in codex's app-server. Claude Code
// accounts are measured in tests/accounts.

// codexHome makes a codex account directory: logged in with an id token for email when email is
// not "", its rate limits (the account/rateLimits/read result) when limits is not "", and an
// app-server mode when mode is not "".
func codexHome(t *testing.T, dir, email, limits, mode string) string {
	t.Helper()
	os.MkdirAll(dir, 0o700)
	if email != "" {
		payload := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"` + email + `"}`))
		auth := `{"auth_mode":"chatgpt","tokens":{"id_token":"eyJhbGciOiJub25lIn0.` + payload + `.c2ln"}}`
		os.WriteFile(filepath.Join(dir, "auth.json"), []byte(auth), 0o600)
	}
	if limits != "" {
		os.WriteFile(filepath.Join(dir, "rate-limits.json"), []byte(limits), 0o600)
	}
	if mode != "" {
		os.WriteFile(filepath.Join(dir, "app-server.mode"), []byte(mode), 0o600)
	}
	return dir
}

// rateLimits is an account/rateLimits/read result with one weekly window, and a second, shorter
// one when sessionPct >= 0.
func rateLimits(weekPct, weekReset int64, sessionPct int, reached string) string {
	secondary := "null"
	if sessionPct >= 0 {
		secondary = fmt.Sprintf(`{"usedPercent":%d,"windowDurationMins":300,"resetsAt":%d}`, sessionPct, weekReset-86400)
	}
	r := "null"
	if reached != "" {
		r = `"` + reached + `"`
	}
	return fmt.Sprintf(`{"ordinaryUsageAllowed":true,"rateLimits":{"limitId":"codex","primary":{"usedPercent":%d,`+
		`"windowDurationMins":10080,"resetsAt":%d},"secondary":%s,"planType":"plus","rateLimitReachedType":%s}}`,
		weekPct, weekReset, secondary, r)
}

type cacheEntry struct {
	WeekPct      *float64 `json:"week_pct"`
	WeekReset    *int64   `json:"week_reset"`
	SessionPct   *float64 `json:"session_pct"`
	SessionReset *int64   `json:"session_reset"`
	Error        *string  `json:"error"`
	Unusable     bool     `json:"unusable"`
}

func readUsageCache(t *testing.T, d string) map[string]cacheEntry {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(d, "usage-cache.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Accounts map[string]cacheEntry `json:"accounts"`
	}
	if err := json.Unmarshal(data, &c); err != nil {
		t.Fatalf("usage-cache.json: %s\n%s", err, data)
	}
	return c.Accounts
}

func tableRow(out, name string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, name+" ") {
			return l
		}
	}
	return ""
}

func TestCodexAccountsMeasured(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	d := filepath.Join(home, ".herdr-hive")
	os.MkdirAll(d, 0o755)
	if out, err := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", filepath.Join(bin, "codex"), "../../tests/fakes/codex").CombinedOutput(); err != nil {
		t.Fatalf("building the stand-in codex: %s\n%s", err, out)
	}
	run := func(t *testing.T, args ...string) (int, string, string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = []string{"HC_HIVE_TEST_MAIN=1", "HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin", "HIVE_USAGE_TIMEOUT=3",
			"HC_SOCKET=" + filepath.Join(home, "no-core.sock")}
		var out, errs bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errs
		cmd.Run()
		return cmd.ProcessState.ExitCode(), out.String(), errs.String()
	}
	reset := time.Now().Add(72 * time.Hour).Unix()
	// cx also has a model with limits of its own, as the app-server reports it: a bucket beside the
	// account-wide "codex" one, with a weekly window and a shorter one.
	cxLimits := strings.TrimSuffix(rateLimits(22, reset, -1, ""), "}") + fmt.Sprintf(`,"rateLimitsByLimitId":{`+
		`"codex":{"limitId":"codex","primary":{"usedPercent":22,"windowDurationMins":10080,"resetsAt":%d}},`+
		`"codex_spark":{"limitId":"codex_spark","limitName":"GPT-Spark","primary":{"usedPercent":5,"windowDurationMins":300,"resetsAt":%d},`+
		`"secondary":{"usedPercent":64,"windowDurationMins":10080,"resetsAt":%d}}}}`, reset, reset-3600, reset+86400)
	codexHome(t, filepath.Join(home, "homes/cx"), "owner@example.com", cxLimits, "")
	codexHome(t, filepath.Join(home, ".codex-cy"), "", "", "")                                         // logged out
	codexHome(t, filepath.Join(home, ".codex-cz"), "z@example.com", "", "hang")                        // never answers
	codexHome(t, filepath.Join(home, ".codex-cv"), "v@example.com", rateLimits(95, reset, 40, ""), "") // over 90%
	codexHome(t, filepath.Join(home, ".codex-cr"), "r@example.com", rateLimits(50, reset, -1, "primary"), "")
	codexHome(t, filepath.Join(home, ".codex-ce"), "e@example.com", "", "exit") // a noisy stderr, no answer
	os.WriteFile(filepath.Join(d, "accounts.conf"), []byte(`max_age = 30
account work disabled
account cx engine=codex prio=2 week_threshold=80 dir=~/homes/cx
account cy engine=codex prio=1
account cz engine=codex prio=3
account cv engine=codex prio=4
account cr engine=codex prio=5
account ce engine=codex prio=6
`), 0o644)

	code, out, errs := run(t, "accounts", "--refresh")
	if code != 0 {
		t.Fatalf("accounts --refresh: exit %d\n%s%s", code, out, errs)
	}
	c := readUsageCache(t, d)
	if e := c["cx"]; e.WeekPct == nil || *e.WeekPct != 22 || e.WeekReset == nil || *e.WeekReset != reset || e.SessionPct != nil || e.Error != nil {
		t.Errorf("cx: %+v", e)
	}
	if e := c["cy"]; !e.Unusable || e.Error == nil || !strings.Contains(*e.Error, "not logged in") {
		t.Errorf("cy (logged out) is unusable: %+v", e)
	}
	if e := c["cz"]; e.Unusable || e.Error == nil || !strings.Contains(*e.Error, "no answer in time") {
		t.Errorf("cz (hangs) is blind: %+v", e)
	}
	if e := c["cv"]; e.WeekPct == nil || *e.WeekPct != 95 || e.SessionPct == nil || *e.SessionPct != 40 {
		t.Errorf("cv: the 300-minute window is the session: %+v", e)
	}
	if e := c["cr"]; e.WeekPct == nil || *e.WeekPct != 100 {
		t.Errorf("cr: a reached limit is full: %+v", e)
	}
	if e := c["ce"]; e.Error == nil || !strings.HasPrefix(*e.Error, "codex app-server gave no limits: fake app-server: cannot start detail") ||
		strings.ContainsRune(*e.Error, '\x1b') || len([]rune(*e.Error)) > 240 {
		t.Errorf("ce: the stderr line goes into the cache tidied: %+v", e)
	}

	// The model's weekly limit is a column of its own, named as codex names it, with its reset
	// because it is not the week's; it changes nothing in the status.
	if h := regexp.MustCompile(`(?m)^ACCOUNT .* WEEK RESET +WEEK \(GPT-Spark\) +STATUS$`); !h.MatchString(out) {
		t.Errorf("no per-model column in the header:\n%s", out)
	}
	row := tableRow(out, "cx")
	if !regexp.MustCompile(`^cx +codex +2 +week 80% +owner@example\.com +- +- +22% +\S.* 64%, resets \S+ \d\d \d\d:\d\d +available <- SELECTED$`).MatchString(row) {
		t.Errorf("cx row: %q\n%s", row, out)
	}
	if r := tableRow(out, "cv"); !regexp.MustCompile(` 95% .* - +over threshold: week$`).MatchString(r) {
		t.Errorf("cv has no per-model limit: %q", r)
	}
	for name, want := range map[string]string{
		"cy": "UNAVAILABLE: codex is not logged in", "cz": "no data — measurement failed: codex app-server gave no answer in time",
		"cv": "over threshold: week", "cr": "UNAVAILABLE: week 100%", "work": "disabled",
	} {
		if r := tableRow(out, name); !strings.Contains(r, want) || strings.Contains(r, "SELECTED") {
			t.Errorf("%s row: want %q, got %q", name, want, r)
		}
	}
	if !strings.Contains(out, "no account is selectable") {
		t.Errorf("the only Claude Code account is disabled: %s", out)
	}

	// One account on demand: only it is measured, the others keep their entries.
	os.WriteFile(filepath.Join(home, ".codex-cv", "rate-limits.json"), []byte(rateLimits(30, reset, -1, "")), 0o600)
	os.WriteFile(filepath.Join(home, "homes/cx", "rate-limits.json"), []byte(rateLimits(99, reset, -1, "")), 0o600)
	code, out, errs = run(t, "accounts", "--refresh", "cv")
	if code != 0 {
		t.Fatalf("accounts --refresh cv: exit %d\n%s%s", code, out, errs)
	}
	c = readUsageCache(t, d)
	if e := c["cv"]; e.WeekPct == nil || *e.WeekPct != 30 {
		t.Errorf("cv measured again: %+v", e)
	}
	if e := c["cx"]; e.WeekPct == nil || *e.WeekPct != 22 {
		t.Errorf("cx not measured again: %+v", e)
	}
	// A disabled account is measured on demand too, shown on a line of its own and never picked.
	codexHome(t, filepath.Join(home, ".codex-cd"), "d@example.com", rateLimits(7, reset, -1, ""), "")
	conf, _ := os.ReadFile(filepath.Join(d, "accounts.conf"))
	os.WriteFile(filepath.Join(d, "accounts.conf"), append(conf, "account cd engine=codex prio=0 disabled\n"...), 0o644)
	code, out, errs = run(t, "accounts", "--refresh", "cd")
	if code != 0 || !regexp.MustCompile(`(?m)^cd \(disabled in accounts\.conf\): week 7%, resets \S+ \d\d \d\d:\d\d$`).MatchString(out) {
		t.Errorf("accounts --refresh cd (disabled): exit %d\n%s%s", code, out, errs)
	}
	if r := tableRow(out, "cd"); !strings.Contains(r, "disabled") || strings.Contains(r, "7%") {
		t.Errorf("cd row stays disabled: %q", r)
	}
	if code, _, errs := run(t, "accounts", "--refresh", "../x"); code != 1 || !strings.Contains(errs, "is not an account name") {
		t.Errorf("a name that cannot be an account: exit %d, %s", code, errs)
	}
	if code, _, errs := run(t, "accounts", "cv"); code != 2 || !strings.Contains(errs, "accounts: unknown argument cv") {
		t.Errorf("a name without --refresh: exit %d, %s", code, errs)
	}
}
