package accounts

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const now = int64(1_800_000_000)

// cacheOf builds a cache as the cache() helper of tests/accounts does:
// "<name>:<age s>:<session %|->:<session reset in s|->:<week %>:<week reset in s|->".
func cacheOf(t *testing.T, specs ...string) *Cache {
	t.Helper()
	c := &Cache{}
	n := func(s string, base int64) *Num {
		if s == "-" {
			return nil
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		x := Int(base + v)
		return &x
	}
	for _, spec := range specs {
		f := strings.Split(spec, ":")
		age, _ := strconv.ParseInt(f[1], 10, 64)
		c.Set(f[0], Entry{Measured: true, MeasuredAt: Int(now - age),
			SessionPct: n(f[2], 0), SessionReset: n(f[3], now), WeekPct: n(f[4], 0), WeekReset: n(f[5], now)})
	}
	return c
}

func confOf(t *testing.T, text string) *Conf {
	t.Helper()
	c, err := ParseConf(text, "accounts.conf")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const three = `max_age = 10
account alpha    prio=1  week_threshold=90
account beta     prio=2  week_threshold=90
account default  prio=3  week_threshold=90
`

const ceilings = `account alpha    prio=1  week_threshold=100
account beta     prio=2  week_threshold=80  hard
account gamma    prio=3  week_threshold=80  hard
account default  prio=4  week_threshold=60  hard
`

const weekly = `account alpha    prio=1  week_threshold=100
account default  prio=2  week_threshold=80  hard
`

// The selection cases of tests/accounts: the first account of the ranking with its reason, as
// `hc-hive accounts --pick` prints it ("<name> — <reason>"), or the refusal when nothing is selectable.
func TestRank(t *testing.T) {
	cases := []struct {
		name    string
		conf    string
		cache   []string
		pick    string // exact line, or a regexp when it starts with ^
		refusal []string
	}{
		{"lowest prio under its threshold", three, []string{"alpha:60:10:3600:20:432000", "beta:60:0:-:0:432000", "default:60:0:-:0:432000"},
			"alpha — prio 1, session 10%, week 20%, under its threshold (week 90%)", nil},
		{"prio 1 over threshold: prio 2 takes it", three, []string{"alpha:60:10:3600:95:432000", "beta:60:30:3600:40:432000", "default:60:0:-:0:432000"},
			"beta — prio 2, session 30%, week 40%, under its threshold (week 90%); passed over: alpha (over threshold: week)", nil},
		{"full accounts are never taken; 89% is under 90%", three, []string{"alpha:60:10:3600:100:432000", "beta:60:100:3600:40:432000", "default:60:89:3600:89:432000"},
			"default — prio 3, session 89%, week 89%, under its threshold (week 90%); passed over: alpha (UNAVAILABLE: week 100%), beta (UNAVAILABLE: session 100%)", nil},
		{"the threshold is weekly: a session at 99% is still room", three, []string{"alpha:60:99:3600:10:432000", "beta:60:0:-:0:432000", "default:60:0:-:0:432000"},
			"alpha — prio 1, session 99%, week 10%, under its threshold (week 90%)", nil},
		{"all over threshold: the first by prio, as a last resort", three, []string{"alpha:60:10:3600:90:432000", "beta:60:10:3600:95:432000", "default:60:10:3600:99:432000"},
			"alpha — LAST RESORT — no account is under its threshold; prio 1, session 10%, week 90%, its threshold (week 90%) is not hard", nil},
		{"a session threshold takes the account out of the first choice", "account alpha prio=1 week_threshold=90 session_threshold=80\naccount beta prio=2 week_threshold=90\n",
			[]string{"alpha:60:85:3600:10:432000", "beta:60:85:3600:10:432000"},
			"beta — prio 2, session 85%, week 10%, under its threshold (week 90%); passed over: alpha (over threshold: session)", nil},
		{"under both of its thresholds: both are named", "account alpha prio=1 week_threshold=90 session_threshold=80\naccount beta prio=2 week_threshold=90\n",
			[]string{"alpha:60:70:3600:10:432000", "beta:60:85:3600:10:432000"},
			"alpha — prio 1, session 70%, week 10%, under its threshold (week 90%, session 80%)", nil},
		{"hard: over its threshold not even a last resort", "account alpha prio=1 week_threshold=90 hard\naccount beta prio=2 week_threshold=90\naccount default prio=3 week_threshold=90 hard\n",
			[]string{"alpha:60:10:3600:95:432000", "beta:60:10:3600:95:432000", "default:60:10:3600:95:432000"},
			`^beta — LAST RESORT .*passed over: alpha \(over threshold: week \(hard\)\)$`, nil},
		{"nothing selectable", "account alpha prio=1 week_threshold=90 hard\naccount beta prio=2 week_threshold=90\naccount default prio=3 week_threshold=90 hard\n",
			[]string{"alpha:60:10:3600:95:432000", "beta:60:10:3600:100:172800", "default:60:10:3600:91:432000"},
			"", []string{`alpha: over threshold: week \(hard\) — room again`, `beta: UNAVAILABLE: week 100% — room again [A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2}`,
				`force an account with --account NAME`}},
		{"disabled: never taken, even when the only one with room", "account alpha prio=1 week_threshold=90 disabled\naccount beta prio=2 week_threshold=90\n",
			[]string{"alpha:60:0:-:0:432000", "beta:60:10:3600:95:432000"}, `^beta — LAST RESORT`, nil},
		{"a full window whose reset has passed is room again", three, []string{"alpha:60:100:-30:20:432000", "beta:60:0:-:0:432000", "default:60:0:-:0:432000"},
			`^alpha — prio 1, session 0%, week 20%`, nil},
		{"prio decides, not the order in the file", "account default prio=3\naccount beta prio=2\naccount alpha prio=1\n",
			[]string{"alpha:60:10:3600:20:432000", "beta:60:0:-:0:432000", "default:60:0:-:0:432000"}, `^alpha — prio 1`, nil},
		{"thresholds are per account", "account alpha prio=1 week_threshold=50\naccount beta prio=2 week_threshold=90\n",
			[]string{"alpha:60:20:3600:60:432000", "beta:60:20:3600:60:432000"}, `^beta — prio 2, .*passed over: alpha \(over threshold: week\)$`, nil},
		{"a 100% threshold: taken until full", ceilings, []string{"alpha:60:99:3600:99:432000", "beta:60:0:-:0:432000", "gamma:60:0:-:0:432000", "default:60:0:-:0:432000"},
			"alpha — prio 1, session 99%, week 99%, under its threshold (week 100%)", nil},
		{"first full, second at its 80% ceiling: the third takes it", ceilings,
			[]string{"alpha:60:10:3600:100:432000", "beta:60:10:3600:80:432000", "gamma:60:99:3600:79:432000", "default:60:0:-:0:432000"},
			"gamma — prio 3, session 99%, week 79%, under its threshold (week 80%); passed over: alpha (UNAVAILABLE: week 100%), beta (over threshold: week (hard))", nil},
		{"every ceiling reached", ceilings,
			[]string{"alpha:60:100:7230:10:500000", "beta:60:10:3600:85:86430", "gamma:60:10:3600:90:259230", "default:60:10:3600:60:432030"},
			"", []string{`alpha: UNAVAILABLE: session 100% — room again [A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} \(in 2h00m\)`,
				`beta: over threshold: week \(hard\) — room again .* \(in 1d0h\)`, `gamma: over threshold: week \(hard\) — room again .* \(in 3d0h\)`,
				`default: over threshold: week \(hard\) — room again .* \(in 5d0h\)`,
				`First to get room: alpha, [A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} \(in 2h00m\)\.`,
				`Wait for that reset, or force an account with --account NAME\.$`}},
		{"the first reset can belong to an account further down", ceilings,
			[]string{"alpha:60:10:3600:100:500000", "beta:60:10:3600:85:7230", "gamma:60:10:3600:90:259230", "default:60:10:3600:60:432030"},
			"", []string{`First to get room: beta, .* \(in 2h00m\)\.`}},
		{"stale: an old 'full' is still full, an old 'available' is taken blind", three,
			[]string{"alpha:1200:10:3600:100:172800", "beta:1200:10:3600:10:432000", "default:1200:10:3600:10:432000"},
			"beta — BLIND — no fresh usage data: last measured 20 min ago (session 10%, week 10%); prio 2; passed over: alpha (UNAVAILABLE: week 100%)", nil},
		{"stale: last seen over its threshold goes behind one last seen under it", three,
			[]string{"alpha:1200:57:14400:98:500000", "beta:1200:100:9000:11:500000", "default:1200:2:14400:11:500000"},
			"default — BLIND — no fresh usage data: last measured 20 min ago (session 2%, week 11%); prio 3; passed over: alpha (over threshold: week, stale), beta (UNAVAILABLE: session 100%)", nil},
		{"stale, every account over its threshold: the first by prio", three,
			[]string{"alpha:1200:10:14400:95:500000", "beta:1200:10:14400:91:500000", "default:1200:100:14400:10:500000"},
			"alpha — BLIND — no fresh usage data: last measured 20 min ago (session 10%, week 95%); prio 1", nil},
		{"a never-measured account keeps its priority among blind ones", three,
			[]string{"beta:1200:10:14400:10:500000", "default:1200:10:14400:10:500000"},
			"alpha — BLIND — no fresh usage data: no data; prio 1", nil},
		{"week only: taken up to its 100%", weekly, []string{"alpha:60:-:-:99:172800", "default:60:-:-:10:86400"},
			"alpha — prio 1, week 99%, under its threshold (week 100%)", nil},
		{"week only: first full, the second under its 80%", weekly, []string{"alpha:60:-:-:100:172800", "default:60:-:-:79:86400"},
			"default — prio 2, week 79%, under its threshold (week 80%); passed over: alpha (UNAVAILABLE: week 100%)", nil},
		{"week only, both at their limit", weekly, []string{"alpha:60:-:-:100:172830", "default:60:-:-:80:86430"},
			"", []string{`alpha: UNAVAILABLE: week 100% — room again .* \(in 2d0h\)`, `default: over threshold: week \(hard\) — room again .* \(in 1d0h\)`,
				`First to get room: default, .* \(in 1d0h\)\.`}},
		{"week only: a session_threshold does not block", "account alpha prio=1 week_threshold=90 session_threshold=50\naccount default prio=2 week_threshold=90\n",
			[]string{"alpha:60:-:-:20:172800", "default:60:-:-:10:86400"}, "alpha — prio 1, week 20%, under its threshold (week 90%, session 50%)", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			conf, cache := confOf(t, c.conf), cacheOf(t, c.cache...)
			ranked := Rank(conf, cache, now)
			if c.refusal != nil {
				if len(ranked) > 0 {
					t.Fatalf("picked %s — %s; want a refusal", ranked[0].Name, ranked[0].Reason)
				}
				msg := Refusal(conf, cache, now)
				for _, re := range c.refusal {
					if !regexp.MustCompile(`(?m)` + re).MatchString(msg) {
						t.Errorf("refusal misses %q:\n%s", re, msg)
					}
				}
				return
			}
			if len(ranked) == 0 {
				t.Fatalf("nothing selectable:\n%s", Refusal(conf, cache, now))
			}
			got := ranked[0].Name + " — " + ranked[0].Reason
			if strings.HasPrefix(c.pick, "^") {
				if !regexp.MustCompile(c.pick).MatchString(got) {
					t.Errorf("got  %q\nwant %s", got, c.pick)
				}
			} else if got != c.pick {
				t.Errorf("got  %q\nwant %q", got, c.pick)
			}
		})
	}
}

// The room cases of the revive section of tests/accounts: a drone keeps its account while it has
// room, and leaves it only on evidence.
func TestRoom(t *testing.T) {
	conf := confOf(t, three)
	cases := []struct {
		name, account string
		cache         []string
		ok            bool
		why           string
	}{
		{"room: stays", "alpha", []string{"alpha:60:10:3600:20:432000"}, true, "session 10%, week 20%, under its threshold (week 90%)"},
		{"full: no room", "beta", []string{"beta:60:100:3600:5:432000"}, false, "UNAVAILABLE: session 100%"},
		{"over threshold: no room", "alpha", []string{"alpha:60:0:-:95:432000"}, false, "over threshold: week"},
		{"a session at 99% is room", "beta", []string{"beta:60:99:3600:10:432000"}, true, "session 99%, week 10%, under its threshold (week 90%)"},
		{"stale but under: room, and says how old", "beta", []string{"beta:1200:5:3600:10:432000"}, true, "session 5%, week 10%, under its threshold (week 90%), measured 20 min ago"},
		{"not measured: keeps it", "beta", nil, true, "no data"},
		{"outside accounts.conf: keeps it", "gamma", nil, true, "gamma is not in accounts.conf"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ok, why := Room(conf, cacheOf(t, c.cache...), c.account, now)
			if ok != c.ok || why != c.why {
				t.Errorf("got %v %q, want %v %q", ok, why, c.ok, c.why)
			}
		})
	}
}
