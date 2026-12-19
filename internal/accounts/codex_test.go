package accounts

import (
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/engine"
)

func TestConfEngineAndDir(t *testing.T) {
	for _, tc := range []struct {
		line, engine, dir, err string
	}{
		{"account alt", "claude", "", ""},
		{"account alt engine=claude", "claude", "", ""},
		{"account cx engine=codex", "codex", "", ""},
		{"account cx engine=codex dir=/srv/cx", "codex", "/srv/cx", ""},
		{"account cx dir=~/.codex engine=codex", "codex", "/home/u/.codex", ""},
		{"account cx engine=opencode", "", "", "'engine=opencode' not understood"},
		{"account cx dir=/srv/cx", "", "", "'dir=/srv/cx' needs engine=codex"},
		{"account cx engine=codex dir=rel/cx", "", "", "'dir=rel/cx' is not an absolute path"},
		{"account cx engine=codex dir=", "", "", "'dir=' not understood"},
	} {
		c, err := parseConf(tc.line+"\n", "accounts.conf", "/home/u")
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%q: want error %q, got %v", tc.line, tc.err, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %s", tc.line, err)
			continue
		}
		if a := c.Accounts[0]; a.Engine != tc.engine || a.Dir != tc.dir {
			t.Errorf("%q: engine %q dir %q", tc.line, a.Engine, a.Dir)
		}
	}
}

func TestLimitsEntry(t *testing.T) {
	week := func(p float64) engine.LimitWindow {
		return engine.LimitWindow{UsedPct: p, Minutes: 10080, ResetsAt: now + 3600}
	}
	five := func(p float64) engine.LimitWindow {
		return engine.LimitWindow{UsedPct: p, Minutes: 300, ResetsAt: now + 60}
	}
	for _, tc := range []struct {
		name          string
		l             engine.Limits
		session, week string // "-" = no such limit
	}{
		{"one weekly window", engine.Limits{Windows: []engine.LimitWindow{week(22)}}, "-", "22"},
		{"a fraction stays", engine.Limits{Windows: []engine.LimitWindow{week(22.5)}}, "-", "22.5"},
		{"five hours is the session", engine.Limits{Windows: []engine.LimitWindow{five(40), week(10)}}, "40", "10"},
		{"two of one kind: the fuller", engine.Limits{Windows: []engine.LimitWindow{week(10), week(30)}}, "-", "30"},
		{"unknown length is the week", engine.Limits{Windows: []engine.LimitWindow{five(40), {UsedPct: 100}}}, "40", "100"},
		{"no weekly window: 0%", engine.Limits{Windows: []engine.LimitWindow{five(40)}}, "40", "0"},
		{"reached: the fullest goes to 100", engine.Limits{Windows: []engine.LimitWindow{five(40), week(60)}, Reached: true}, "40", "100"},
		{"reached, session fuller", engine.Limits{Windows: []engine.LimitWindow{five(70), week(60)}, Reached: true}, "100", "60"},
		{"reached, already at 100", engine.Limits{Windows: []engine.LimitWindow{five(100), week(60)}, Reached: true}, "100", "60"},
		{"reached without windows", engine.Limits{Reached: true}, "-", "100"},
	} {
		e := LimitsEntry(tc.l, now)
		got := func(n *Num) string {
			if n == nil {
				return "-"
			}
			return n.String()
		}
		if got(e.SessionPct) != tc.session || got(e.WeekPct) != tc.week || !e.Measured {
			t.Errorf("%s: session %s week %s", tc.name, got(e.SessionPct), got(e.WeekPct))
		}
	}
}
