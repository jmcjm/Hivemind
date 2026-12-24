package cli

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// codex accounts in accounts.conf, measured over the stand-in codex's app-server.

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

func TestUsageIsGone(t *testing.T) {
	swarm(t)
	code, out, errs := run(t, "usage", "--account", "cx")
	if code != 1 || out != "" || strings.Count(errs, "\n") != 1 || !strings.Contains(errs, "hive accounts --refresh <account>") {
		t.Errorf("usage: exit %d\n%s%s", code, out, errs)
	}
}
