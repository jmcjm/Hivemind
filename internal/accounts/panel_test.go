package accounts

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// panelText is a /usage panel in the real layout, as the panel() helper of tests/accounts builds
// it. session "-" leaves the "Current session" section out; a reset "" leaves its line out. The
// per-model section and the "contributing" lines carry numbers of their own on purpose: a parser
// that reads the wrong line shows up as 77% or 93%.
func panelText(session, sessionReset, week, weekReset string) string {
	var b strings.Builder
	b.WriteString("   Settings  Status   Config   Usage   Stats\n\n   Session\n\n   Total cost:            $0.0000\n\n")
	if session != "-" {
		fmt.Fprintf(&b, "   Current session\n   ███▌                                               %s%% used\n", session)
		if sessionReset != "" {
			fmt.Fprintf(&b, "   %s\n", sessionReset)
		}
	}
	fmt.Fprintf(&b, "\n   Current week (all models)\n   █████                                              %s%% used\n", week)
	if weekReset != "" {
		fmt.Fprintf(&b, "   %s\n", weekReset)
	}
	b.WriteString("\n   Current week (Fable)\n   ██████████████                                     77% used\n   Resets Nov 1, 1am (Europe/Berlin)\n\n")
	b.WriteString("   What's contributing to your limits usage?\n\n   93% of your usage was at >150k context\n")
	b.WriteString("   88% of your usage was while 4+ sessions ran in parallel\n\n   Esc to cancel\n")
	return b.String()
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "tests", "accounts", "fixtures", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The cases of the parser section of tests/accounts, with the machine's zone at Europe/Berlin as
// that suite sets it.
func TestParsePanel(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	saved := time.Local
	time.Local = berlin
	t.Cleanup(func() { time.Local = saved })
	at := func(s string) int64 {
		tm, err := time.ParseInLocation("2006-01-02 15:04:05", s, berlin)
		if err != nil {
			tm, err = time.ParseInLocation("2006-01-02 15:04", s, berlin)
		}
		if err != nil {
			t.Fatal(err)
		}
		return tm.Unix()
	}
	warsaw, _ := time.LoadLocation("Europe/Warsaw")
	ptr := func(v int64) *int64 { return &v }
	str := func(s string) *string { return &s }
	const any = -1 // a field the case does not check
	type want struct {
		session      int // -1 unchecked, -2 null
		sessionReset *int64
		week         int
		weekReset    *int64
		weekText     *string
		nullResets   bool // session_reset and week_reset must be null where not given
	}
	cases := []struct {
		name  string
		text  string
		at    string
		want  want
		error string
	}{
		{name: "real panel, loading", text: fixture(t, "panel-loading.txt"), at: "2026-10-08 15:49:53",
			want: want{session: 35, sessionReset: ptr(at("2026-10-08 16:10")), week: 10, weekReset: ptr(at("2026-10-15 09:00"))}},
		{name: "real panel with '93% of your usage' lines", text: fixture(t, "panel-settled.txt"), at: "2026-10-08 15:49:53",
			want: want{session: 35, week: 10}},
		{name: "exhausted: 100%, not the 77% of the per-model section; reset with minutes",
			text: panelText("100", "Resets 5:29pm (Europe/Berlin)", "100", "Resets Oct 12, 3:59pm (Europe/Berlin)"), at: "2026-10-08 15:31",
			want: want{session: 100, week: 100, weekReset: ptr(at("2026-10-12 15:59"))}},
		{name: "no session window: 0%, no reset", text: panelText("0", "", "23", "Resets Oct 12, 4pm (Europe/Berlin)"), at: "2026-10-08 15:31",
			want: want{session: 0, week: 23, nullResets: true, weekReset: ptr(at("2026-10-12 16:00"))}},
		{name: "a bare time already behind us is tomorrow's; a date without a year rolls into next year",
			text: panelText("50", "Resets 2:10am (Europe/Berlin)", "5", "Resets Jan 2, 9am (Europe/Berlin)"), at: "2026-12-30 23:30",
			want: want{session: 50, sessionReset: ptr(at("2026-12-31 02:10")), week: 5, weekReset: ptr(at("2027-01-02 09:00"))}},
		{name: "the panel's own zone; a reset across the DST change keeps its wall time",
			text: panelText("50", "Resets 3pm (America/New_York)", "5", "Resets Oct 28, 9am (Europe/Berlin)"), at: "2026-10-22 15:00",
			want: want{session: 50, sessionReset: ptr(at("2026-10-22 21:00")), week: 5, weekReset: ptr(at("2026-10-28 09:00"))}},
		{name: "no zone = local time; 12am is midnight; 'Oct 12 at' is understood",
			text: panelText("50", "Resets 6pm", "5", "Resets Oct 12 at 12am"), at: "2026-10-08 15:00",
			want: want{session: 50, sessionReset: ptr(at("2026-10-08 18:00")), week: 5, weekReset: ptr(at("2026-10-12 00:00"))}},
		{name: "12:30pm is half past noon; unknown wording: percent read, no epoch, text kept",
			text: panelText("50", "Resets 12:30pm (Europe/Berlin)", "5", "Resets tomorrow at noon"), at: "2026-10-08 10:00",
			want: want{session: 50, sessionReset: ptr(at("2026-10-08 12:30")), week: 5, weekText: str("tomorrow at noon")}},
		{name: "a weekly section without '(all models)'",
			text: "   Current session\n   ██   12% used\n\n   Current week\n   █   34% used\n   Resets Oct 12, 4pm\n", at: "2026-10-08 10:00",
			want: want{session: 12, week: 34}},
		{name: "a fraction is its whole part, not its tail; '<1% used' is 1",
			text: "   Current session\n   ██   35.5% used\n   Resets 6pm\n\n   Current week (all models)\n   █   <1% used\n   Resets Oct 12, 4pm\n", at: "2026-10-08 10:00",
			want: want{session: 35, week: 1}},
		{name: "over 100 is read as printed; a decimal comma is a fraction too",
			text: "   Current session\n   ██████   103% used\n   Resets 6pm\n\n   Current week (all models)\n   █   95,5% used\n   Resets Oct 12, 4pm\n", at: "2026-10-08 10:00",
			want: want{session: 103, week: 95}},
		{name: "a login screen is refused",
			text: " Welcome to Claude Code\n\n ❯ 1. Claude account with subscription\n   2. Anthropic Console account\n", at: "2026-10-08 10:00",
			error: `the /usage panel was not understood: no "Current week (all models)" section`},
		{name: "a panel without the weekly section is refused",
			text: "   Current session\n   ██   12% used\n   Resets 6pm\n\n   93% of your usage was at >150k context\n", at: "2026-10-08 10:00",
			error: `no "Current week (all models)" section`},
		{name: "a section whose percentage has not loaded is refused",
			text: "   Current session\n\n   Current week (all models)\n   █   34% used\n", at: "2026-10-08 10:00",
			error: `the /usage panel was not understood: no percentage under "Current session"`},
		{name: "week only: no session limit", text: fixture(t, "panel-week-only.txt"), at: "2026-11-04 15:40",
			want: want{session: -2, week: 60, weekReset: ptr(time.Date(2026, 11, 5, 13, 0, 0, 0, warsaw).Unix()), nullResets: true}},
		{name: "rate limited per model: the week of all models decides",
			text: "   Current week (all models)\n   ██████   97% used\n   Resets Nov 5, 1pm (Europe/Berlin)\n\n   Current week (Fable)\n   Rate limited until 4:48pm\n\n   Per-model breakdown unavailable (rate limited until 4:48pm)\n   r to retry · Esc to cancel\n",
			at:   "2026-11-04 15:40", want: want{session: -2, week: 97, weekReset: ptr(at("2026-11-05 13:00"))}},
		{name: "a session section that is there must carry its percentage",
			text: "   Current session\n   Rate limited until 4:48pm\n\n   Current week (all models)\n   █   34% used\n", at: "2026-11-04 15:40",
			error: `no percentage under "Current session"`},
		{name: "a digit right before the number is not a percentage of its own",
			text: "   Current week\n   x1035% used 7% used\n", at: "2026-10-08 10:00", want: want{session: -2, week: 7}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, why := ParsePanel(c.text, at(c.at))
			if c.error != "" {
				if p != nil || !strings.Contains(why, c.error) {
					t.Fatalf("got %+v, %q; want refusal containing %q", p, why, c.error)
				}
				return
			}
			if why != "" {
				t.Fatalf("refused: %s", why)
			}
			w := c.want
			switch {
			case w.session == -2 && p.SessionPct != nil:
				t.Errorf("session %d, want null", *p.SessionPct)
			case w.session >= 0 && (p.SessionPct == nil || *p.SessionPct != w.session):
				t.Errorf("session %v, want %d", p.SessionPct, w.session)
			}
			if w.week != any && p.WeekPct != w.week {
				t.Errorf("week %d, want %d", p.WeekPct, w.week)
			}
			eqReset := func(what string, got, want *int64) {
				switch {
				case want != nil && (got == nil || *got != *want):
					t.Errorf("%s reset %v, want %d", what, deref(got), *want)
				case want == nil && w.nullResets && got != nil:
					t.Errorf("%s reset %d, want null", what, *got)
				}
			}
			eqReset("session", p.SessionReset, w.sessionReset)
			eqReset("week", p.WeekReset, w.weekReset)
			if w.weekText != nil && (p.WeekText == nil || *p.WeekText != *w.weekText) {
				t.Errorf("week reset text %v, want %q", p.WeekText, *w.weekText)
			}
			if w.weekText != nil && p.WeekReset != nil {
				t.Errorf("week reset %d guessed from %q", *p.WeekReset, *w.weekText)
			}
		})
	}
}

func deref(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}
