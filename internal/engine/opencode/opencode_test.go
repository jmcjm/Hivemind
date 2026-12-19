package opencode

import (
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/drone"
)

// What revive and move accept to resume an opencode drone from; every refusal comes before
// anything is closed, so a shape let through here is a drone lost.
func TestValidateMeta(t *testing.T) {
	cases := []struct {
		meta string
		err  string // substring; "" = accepted
	}{
		{`{"engine":"opencode","session_id":"ses_0123456789abcdef0123456789abcdef","model":"groq/openai/gpt-oss-20b"}`, ""},
		{`{"engine":"opencode","session_id":"ses_d749cbda4ffek4cAv0F5Qh08bv","model":"anthropic/claude-x"}`, ""},
		{`{"engine":"opencode","session_id":"ses_1","model":"openrouter/anthropic/claude-x#high"}`, ""},
		{`{"engine":"opencode","session_id":"ses_1","model":"my-prov.v2/m"}`, ""},
		{`{"session_id":"ses_1","model":"a/b"}`, "runs engine 'claude', not opencode"},
		{`{"engine":"codex","session_id":"ses_1","model":"a/b"}`, "runs engine 'codex', not opencode"},
		{`{"engine":"opencode","session_id":"0b6f8a3e-uuid","model":"a/b"}`, "opencode takes only ids starting with 'ses'"},
		{`{"engine":"opencode","session_id":"","model":"a/b"}`, "opencode takes only ids starting with 'ses'"},
		{`{"engine":"opencode","session_id":"ses_1; rm -rf /","model":"a/b"}`, "opencode takes only ids starting with 'ses'"},
		{`{"engine":"opencode","session_id":"ses_1"}`, "has no model"},
		{`{"engine":"opencode","session_id":"ses_1","model":"gpt-4"}`, "opencode takes <provider>/<model>"},
		{`{"engine":"opencode","session_id":"ses_1","model":"/gpt-4"}`, "opencode takes <provider>/<model>"},
		{`{"engine":"opencode","session_id":"ses_1","model":"a/"}`, "opencode takes <provider>/<model>"},
		{`{"engine":"opencode","session_id":"ses_1","model":"a/b c"}`, "opencode takes <provider>/<model>"},
	}
	for _, c := range cases {
		m, err := drone.ParseMeta([]byte(c.meta))
		if err != nil {
			t.Fatal(err)
		}
		err = Engine{}.ValidateMeta(m)
		switch {
		case c.err == "" && err != nil:
			t.Errorf("%s: refused: %s", c.meta, err)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%s: got %v, want %q", c.meta, err, c.err)
		}
	}
}
