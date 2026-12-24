package accounts

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"
)

// clockAt is an epoch as "%b %d %H:%M" in local time, with English month names whatever the
// locale, as Python's time.strftime printed them.
func clockAt(t float64) string {
	tm := time.Unix(int64(math.Floor(t)), 0).In(time.Local)
	return fmt.Sprintf("%s %02d %02d:%02d", tm.Month().String()[:3], tm.Day(), tm.Hour(), tm.Minute())
}

// TableOptions are what the table needs from the process.
type TableOptions struct {
	Color  bool   // stdout is a terminal and NO_COLOR is unset
	Pinned string // HIVE_ACCOUNT
	Home   string // where the accounts' configs live, for the e-mail column
	Now    int64
	Prog   string // the program its hints name
}

type cell struct {
	color string
	text  string
}

// Table writes the table of the accounts command.
func Table(w io.Writer, c *Conf, cache *Cache, o TableOptions) {
	paint := func(code, s string, width int) string {
		out := s
		if o.Color && code != "" {
			out = "\x1b[" + code + "m" + s + "\x1b[0m"
		}
		return out + strings.Repeat(" ", max(0, width-pyLen(s)))
	}
	kindColor := map[Kind]string{KindOK: "32", KindOver: "33", KindNoData: "33", KindOverHard: "31", KindFull: "31",
		KindUnusable: "31", KindDisabled: "2"}
	now := o.Now
	// Each engine has a pick of its own: the top of its ranking is SELECTED, for its drones.
	// HIVE_ACCOUNT pins the Claude Code one.
	ranked := Rank(c.ForEngine(EngineClaude), cache, now)
	selected := map[string]bool{}
	switch {
	case o.Pinned != "":
		selected[o.Pinned] = true
	case len(ranked) > 0:
		selected[ranked[0].Name] = true
	}
	withCodex := c.HasEngine(EngineCodex)
	var codexRanked []Ranked
	if withCodex {
		if codexRanked = Rank(c.ForEngine(EngineCodex), cache, now); len(codexRanked) > 0 {
			selected[codexRanked[0].Name] = true
		}
	}
	email := func(a Account) string {
		if a.Engine != EngineCodex {
			return Email(o.Home, a.Name)
		}
		if r, ok := usageReader(EngineCodex); ok {
			if s := r.Email(CodexDir(o.Home, a)); s != "" {
				return s
			}
		}
		return "-"
	}
	// The session columns stay only while some measurement still has a session limit (an older
	// Claude Code); with the week alone they would be two columns of '-' on every row.
	withSession := false
	for _, a := range c.Accounts {
		if !a.Disabled && viewOf(cache.Get(a.Name), now).session.pct != nil {
			withSession = true
		}
	}
	// A column for each per-model weekly limit some enabled account has, by the name the panel
	// gives it, in the order they first appear. Information only: STATUS and the pick stay on the
	// all-models week.
	var models []string
	for _, a := range c.Accounts {
		if e := cache.Get(a.Name); !a.Disabled && e.Measured {
			for _, m := range e.Models {
				if !slices.Contains(models, m.Name) {
					models = append(models, m.Name)
				}
			}
		}
	}
	var rows [][]cell
	var measured []float64
	for _, a := range c.Accounts {
		e := cache.Get(a.Name)
		kind, text := status(a, e, now)
		v := viewOf(e, now)
		if !a.Disabled && v.measured {
			measured = append(measured, v.measuredAt.Float64())
		}
		pct := func(key string) cell {
			if !v.measured || a.Disabled || v.win(key).pct == nil {
				return cell{"", "-"}
			}
			p := v.win(key).pct
			code := "32"
			switch {
			case p.Float64() >= 100:
				code = "31"
			case p.Float64() >= float64(a.threshold(key)):
				code = "33"
			}
			return cell{code, p.String() + "%"}
		}
		reset := func(key string, relative bool) cell {
			if a.Disabled || !v.measured {
				return cell{"", "-"}
			}
			win := v.win(key)
			if win.reset != nil && win.reset.Truthy() {
				s := clockAt(win.reset.Float64())
				if relative {
					s += " (in " + until(win.reset.Float64()-float64(now)) + ")"
				}
				return cell{"", s}
			}
			if win.text != nil && *win.text != "" {
				return cell{"", *win.text}
			}
			return cell{"", "-"}
		}
		color := kindColor[kind]
		if selected[a.Name] {
			text += " <- SELECTED"
			if o.Pinned != "" && a.Name == o.Pinned {
				text += " (HIVE_ACCOUNT)"
			}
			color = "32"
		}
		threshold := a.limits()
		if a.Hard {
			threshold += " hard"
		}
		row := []cell{{color, a.Name}, {"", a.Engine}, {"", fmt.Sprint(a.Prio)}, {"", threshold}, {"", email(a)}}
		if withSession {
			row = append(row, pct("session"), reset("session", true))
		}
		row = append(row, pct("week"), reset("week", false))
		for _, name := range models {
			row = append(row, modelCell(a, e, name, now))
		}
		row = append(row, cell{color, text})
		rows = append(rows, row)
	}
	if len(measured) == 0 {
		fmt.Fprintf(w, "usage: never measured — run: %s accounts --refresh\n", o.Prog)
	} else {
		oldest := float64(now) - minOf(measured)
		line := "usage from " + age(oldest) + " ago"
		if oldest > float64(c.MaxAge*60) {
			line += fmt.Sprintf(" — STALE (max_age %d min): a spawn re-measures before it picks; "+
				"refresh now: %s accounts --refresh", c.MaxAge, o.Prog)
		}
		fmt.Fprintln(w, line)
	}
	head := []string{"ACCOUNT", "ENGINE", "PRIO", "THRESHOLD", "EMAIL"}
	if withSession {
		head = append(head, "SESSION", "SESSION RESET")
	}
	head = append(head, "WEEK", "WEEK RESET")
	for _, name := range models {
		head = append(head, "WEEK ("+name+")")
	}
	head = append(head, "STATUS")
	widths := make([]int, len(head))
	for i, h := range head {
		widths[i] = pyLen(h)
		for _, r := range rows {
			widths[i] = max(widths[i], pyLen(r[i].text))
		}
	}
	parts := make([]string, len(head))
	for i, h := range head {
		parts[i] = pyLJust(h, widths[i])
	}
	fmt.Fprintln(w, pyRStrip(strings.Join(parts, "  ")))
	for _, r := range rows {
		for i, c := range r {
			parts[i] = paint(c.color, c.text, widths[i])
		}
		fmt.Fprintln(w, pyRStrip(strings.Join(parts, "  ")))
	}
	switch {
	case o.Pinned != "":
		line := "HIVE_ACCOUNT=" + o.Pinned + " is set: spawn uses it and the automatic selection is off"
		if _, ok := c.Find(o.Pinned); !ok {
			line += " (" + o.Pinned + " is not in accounts.conf)"
		}
		fmt.Fprintln(w, line)
	case len(ranked) == 0 && c.HasEngine(EngineClaude):
		fmt.Fprintln(w, "no account is selectable: a spawn without --account is refused until a limit resets")
	}
	if withCodex && len(codexRanked) == 0 {
		fmt.Fprintln(w, "no codex account is selectable: a codex spawn without --account is refused until a limit resets")
	}
}

// modelCell is the per-model weekly limit of an account: its percentage, with its reset when that
// is not the reset of the all-models week. A limit whose reset has passed is 0%, as the week is.
func modelCell(a Account, e Entry, name string, now int64) cell {
	if a.Disabled || !e.Measured {
		return cell{"", "-"}
	}
	for _, m := range e.Models {
		if m.Name != name {
			continue
		}
		if m.Reset != nil && m.Reset.Truthy() && m.Reset.Float64() <= float64(now) {
			return cell{"", "0%"}
		}
		s := m.Pct.String() + "%"
		if m.Reset != nil && m.Reset.Truthy() && (e.WeekReset == nil || e.WeekReset.Float64() != m.Reset.Float64()) {
			s += ", resets " + clockAt(m.Reset.Float64())
		}
		return cell{"", s}
	}
	return cell{"", "-"}
}

// Describe is one account's last measurement on a line, for an account the table does not show
// (not in accounts.conf, or disabled there): its limits as the table would show them, per-model
// weeks included, or why it could not be measured.
func Describe(e Entry, now int64) string {
	if !e.Measured {
		switch {
		case e.Error != nil && e.Unusable:
			return "UNAVAILABLE: " + *e.Error
		case e.Error != nil:
			return "no data — measurement failed: " + *e.Error
		}
		return "never measured"
	}
	v := viewOf(e, now)
	part := func(label string, w window) string {
		s := label + " " + w.pct.String() + "%"
		switch {
		case w.reset != nil && w.reset.Truthy():
			s += ", resets " + clockAt(w.reset.Float64())
		case w.text != nil && *w.text != "":
			s += ", resets " + *w.text
		}
		return s
	}
	var parts []string
	if v.session.pct != nil {
		parts = append(parts, part("session", v.session))
	}
	parts = append(parts, part("week", v.week))
	for _, m := range e.Models {
		parts = append(parts, "WEEK ("+m.Name+") "+modelCell(Account{}, e, m.Name, now).text)
	}
	s := strings.Join(parts, "; ")
	if e.Error != nil && *e.Error != "" {
		s += " — last measurement FAILED: " + *e.Error
	}
	return s
}

func minOf(xs []float64) float64 {
	m := xs[0]
	for _, x := range xs[1:] {
		m = min(m, x)
	}
	return m
}
