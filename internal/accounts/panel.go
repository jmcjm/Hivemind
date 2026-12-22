package accounts

import (
	"bytes"
	"encoding/json/jsontext"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // the zone a panel names is found even where the system has no zoneinfo
)

// A limit section of the /usage panel is three lines: its label, a bar ending in "N% used", and
// "Resets <when>". Sections are found by label: the panel also prints lines like "93% of your
// usage was at >150k context", which are not limits. The weekly section is required. The session
// section is optional: Claude Code dropped the 5-hour session limit, and a panel without the
// section has no such limit (session fields null). Older panels that still print it are read as
// before.
var sections = []struct {
	key      string
	labels   []string
	optional bool
}{
	{"session", []string{"Current session"}, true},
	{"week", []string{"Current week (all models)", "Current week"}, false},
}

// modelRE is the label of a per-model weekly section, "Current week (Fable)": any name in the
// parentheses but "all models", which is the account-wide week.
var modelRE = regexp.MustCompile(`^Current week \((.+)\)$`)

// pctRE is "N% used" without the guard against a preceding digit, dot or comma, which pctAt
// checks: "35.5% used" is 35, never 5.
var pctRE = regexp.MustCompile(`^([0-9]{1,3})(?:[.,][0-9]+)?%[` + pySpaceClass + `]*used`)

const sp = `[` + pySpaceClass + `]`

var resetRE = regexp.MustCompile(`(?i)^Resets` + sp + `+(?:([a-z]{3})[a-z]*\.?` + sp + `+([0-9]{1,2})(?:` + sp + `*,|` + sp + `+at)?` + sp + `+)?` +
	`([0-9]{1,2})(?::([0-9]{2}))?` + sp + `*([ap]m)?` + sp + `*(?:\(([^)]+)\))?` + sp + `*$`)

var months = map[string]time.Month{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}

// plain is a heading or reset line without the note the panel may hang on it after a middle dot:
// "Current week (all models) · Up to 2x", "Resets Dec 24, 8am (Europe/Berlin) · day 5 of 7".
func plain(line string) string {
	line, _, _ = strings.Cut(line, "·")
	return pyStrip(line)
}

// percent finds the first "N% used" of a line; ok is false when there is none.
func percent(line string) (int, bool) {
	for i := 0; i < len(line); i++ {
		if i > 0 {
			if c := line[i-1]; c >= '0' && c <= '9' || c == '.' || c == ',' {
				continue
			}
		}
		if m := pctRE.FindStringSubmatch(line[i:]); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n, true
		}
	}
	return 0, false
}

// civil is a wall-clock time without a zone, compared field by field as Python compares two
// datetimes of the same zone.
type civil struct {
	y           int
	mo          time.Month
	d, h, mi, s int
	ns          int
}

func civilOf(t time.Time) civil {
	return civil{t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond()}
}

func (c civil) before(o civil) bool {
	a := [...]int{c.y, int(c.mo), c.d, c.h, c.mi, c.s, c.ns}
	b := [...]int{o.y, int(o.mo), o.d, o.h, o.mi, o.s, o.ns}
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// add moves the wall clock by d, as timedelta arithmetic on a datetime does.
func (c civil) add(d time.Duration) civil {
	return civilOf(time.Date(c.y, c.mo, c.d, c.h, c.mi, c.s, c.ns, time.UTC).Add(d))
}

func daysIn(y int, m time.Month) int {
	return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// epoch is the instant of a wall-clock time in loc, resolved as Python resolves fold=0: the
// earlier of two instants in a repeated hour, the offset before the change in a skipped one.
func (c civil) epoch(loc *time.Location) int64 {
	t := time.Date(c.y, c.mo, c.d, c.h, c.mi, c.s, 0, time.UTC).Unix()
	off := func(u int64) int64 { _, o := time.Unix(u, 0).In(loc).Zone(); return int64(o) }
	before := off(t - 26*3600)
	best, found := int64(0), false
	for _, o := range []int64{before, off(t), off(t + 26*3600)} {
		if u := t - o; off(u) == o && (!found || u < best) {
			best, found = u, true
		}
	}
	if !found {
		best = t - before
	}
	return best
}

// resetEpoch reads "Resets 4:10pm (Europe/Berlin)" or "Resets Oct 15, 9am (Europe/Berlin)" as
// seen at the epoch at; ok is false when the wording is not understood.
func resetEpoch(line string, at int64) (int64, bool) {
	m := resetRE.FindStringSubmatch(line)
	if m == nil {
		return 0, false
	}
	loc := time.Local // no zone on the panel = this machine's local time
	if z := pyStrip(m[6]); z != "" && z != "Local" {
		if l, err := time.LoadLocation(z); err == nil {
			loc = l
		}
	}
	base := civilOf(time.Unix(at, 0).In(loc))
	hour, _ := strconv.Atoi(m[3])
	minute := 0
	if m[4] != "" {
		minute, _ = strconv.Atoi(m[4])
	}
	if ap := strings.ToLower(m[5]); ap != "" {
		if hour < 1 || hour > 12 {
			return 0, false
		}
		hour %= 12
		if ap == "pm" {
			hour += 12
		}
	}
	if hour > 23 || minute > 59 {
		return 0, false
	}
	when := base
	when.h, when.mi, when.s, when.ns = hour, minute, 0, 0
	if m[1] != "" {
		month, ok := months[strings.ToLower(m[1])]
		if !ok {
			return 0, false
		}
		day, _ := strconv.Atoi(m[2])
		if day < 1 || day > daysIn(when.y, month) {
			return 0, false
		}
		when.mo, when.d = month, day
		if when.before(base.add(-24 * time.Hour)) { // the panel prints no year: "Jan 2" seen in December
			when.y++
			if when.d > daysIn(when.y, when.mo) {
				return 0, false
			}
		}
	} else if !base.add(-time.Minute).before(when) { // a bare time already behind us is tomorrow's
		when = when.add(24 * time.Hour)
	}
	return when.epoch(loc), true
}

// Panel is a parsed /usage panel. The session fields are nil when the panel has no session limit.
type Panel struct {
	SessionPct   *int
	SessionReset *int64
	SessionText  *string
	WeekPct      int
	WeekReset    *int64
	WeekText     *string
	// Models are the per-model weekly sections, in the panel's order. A section without a
	// percentage (a per-model breakdown that is rate limited itself) is left out.
	Models     []ModelWeek
	MeasuredAt int64
}

// ParsePanel reads a captured /usage panel, measured at the epoch at. why is set, and the panel
// nil, when the text is not a panel this parser understands: the weekly section is required (a
// panel without it is a changed format, or no panel at all, and guessing would report an exhausted
// account as free); a session section that is there must carry its percentage.
func ParsePanel(text string, at int64) (*Panel, string) {
	var lines []string
	for _, l := range pySplitLines(text) {
		lines = append(lines, pyStrip(l))
	}
	p := &Panel{MeasuredAt: at}
	var missing []string
	for _, sec := range sections {
		idx := -1
	find:
		for _, lab := range sec.labels {
			for i, l := range lines {
				if plain(l) == lab {
					idx = i
					break find
				}
			}
		}
		if idx < 0 {
			if !sec.optional {
				missing = append(missing, `no "`+sec.labels[0]+`" section`)
			}
			continue
		}
		pct, reset, text, ok := readSection(lines, idx, at)
		if !ok {
			missing = append(missing, `no percentage under "`+lines[idx]+`"`)
			continue
		}
		if sec.key == "session" {
			p.SessionPct, p.SessionReset, p.SessionText = &pct, reset, text
		} else {
			p.WeekPct, p.WeekReset, p.WeekText = pct, reset, text
		}
	}
	if len(missing) > 0 {
		return nil, "the /usage panel was not understood: " + strings.Join(missing, ", ")
	}
	seen := map[string]bool{}
	for i, l := range lines {
		m := modelRE.FindStringSubmatch(plain(l))
		if m == nil || strings.EqualFold(m[1], "all models") || seen[m[1]] {
			continue
		}
		pct, reset, text, ok := readSection(lines, i, at)
		if !ok {
			continue
		}
		seen[m[1]] = true
		mw := ModelWeek{Name: m[1], Pct: Int(int64(pct)), Text: text}
		if reset != nil {
			n := Int(*reset)
			mw.Reset = &n
		}
		p.Models = append(p.Models, mw)
	}
	return p, ""
}

// readSection reads the limit section whose label is lines[idx]: the percentage on the first
// non-empty line under it, and the reset on the second when that line starts with "Resets". ok
// is false when there is no percentage.
func readSection(lines []string, idx int, at int64) (pct int, reset *int64, text *string, ok bool) {
	var body []string
	for _, l := range lines[idx+1:] {
		if l != "" {
			body = append(body, l)
			if len(body) == 2 {
				break
			}
		}
	}
	if len(body) > 0 {
		pct, ok = percent(body[0])
	}
	if !ok {
		return 0, nil, nil, false
	}
	if len(body) > 1 && strings.HasPrefix(strings.ToLower(body[1]), "resets") {
		line := plain(body[1])
		if e, ok := resetEpoch(line, at); ok {
			reset = &e
		}
		t := pyStrip(string([]rune(line)[len("Resets"):]))
		text = &t
	}
	return pct, reset, text, true
}

// Entry is the cache entry of a fresh measurement.
func (p *Panel) Entry() Entry {
	ip := func(v *int) *Num {
		if v == nil {
			return nil
		}
		n := Int(int64(*v))
		return &n
	}
	ep := func(v *int64) *Num {
		if v == nil {
			return nil
		}
		n := Int(*v)
		return &n
	}
	return Entry{Measured: true, MeasuredAt: Int(p.MeasuredAt), fresh: true,
		SessionPct: ip(p.SessionPct), SessionReset: ep(p.SessionReset), SessionText: p.SessionText,
		WeekPct: ip(&p.WeekPct), WeekReset: ep(p.WeekReset), WeekText: p.WeekText, Models: p.Models}
}

// JSON is the panel as `hive _usage-parse` prints it: Python's json.dumps(indent=1), field order
// included, ASCII only, followed by a newline.
func (p *Panel) JSON() []byte {
	var b bytes.Buffer
	enc := jsontext.NewEncoder(&b, jsontext.Multiline(true), jsontext.WithIndent(" "), jsontext.SpaceAfterColon(true))
	w := &writer{enc: enc}
	e := p.Entry()
	str := func(s *string) string {
		if s == nil {
			return "null"
		}
		return jsonString(*s, true)
	}
	w.tok(jsontext.BeginObject)
	w.field("session_pct", numLit(e.SessionPct))
	w.field("session_reset", numLit(e.SessionReset))
	w.field("session_reset_text", str(e.SessionText))
	w.field("week_pct", numLit(e.WeekPct))
	w.field("week_reset", numLit(e.WeekReset))
	w.field("week_reset_text", str(e.WeekText))
	w.field("measured_at", strconv.FormatInt(p.MeasuredAt, 10))
	if len(p.Models) > 0 { // after the fields the bash parser prints, and only when there are any
		w.tok(jsontext.String("model_weeks"))
		writeModels(w, p.Models, true)
	}
	w.tok(jsontext.EndObject)
	return b.Bytes()
}
