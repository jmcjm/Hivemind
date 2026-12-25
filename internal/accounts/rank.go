package accounts

import (
	"fmt"
	"strings"
)

// window is one limit of an account as it stands now.
type window struct {
	pct   *Num // nil: no such limit, or nothing measured
	reset *Num
	text  *string
}

// view is an entry as it stands NOW: a window whose reset time has passed since the measurement
// is over, and counts as 0% with no reset.
type view struct {
	measured   bool
	measuredAt Num
	session    window
	week       window
}

func (v view) win(key string) window {
	if key == "session" {
		return v.session
	}
	return v.week
}

func viewOf(e Entry, now int64) view {
	v := view{measured: e.Measured, measuredAt: e.MeasuredAt}
	mk := func(pct, reset *Num, text *string) window {
		if pct != nil && reset != nil && reset.Truthy() && reset.Float64() <= float64(now) {
			zero := Int(0)
			return window{pct: &zero}
		}
		return window{pct, reset, text}
	}
	if e.Measured {
		v.session = mk(e.SessionPct, e.SessionReset, e.SessionText)
		v.week = mk(e.WeekPct, e.WeekReset, e.WeekText)
	}
	return v
}

func pctOr0(n *Num) float64 {
	if n == nil {
		return 0
	}
	return n.Float64()
}

// Kind is the state of an account in the ranking.
type Kind string

const (
	KindDisabled Kind = "disabled"
	KindUnusable Kind = "unusable"
	KindNoData   Kind = "nodata"
	KindFull     Kind = "full"
	KindOverHard Kind = "over_hard"
	KindOver     Kind = "over"
	KindOK       Kind = "ok"
)

// status is the state of an account and the text the table and the reasons show for it.
func status(a Account, e Entry, now int64) (Kind, string) {
	if a.Disabled {
		return KindDisabled, "disabled"
	}
	if e.Unusable {
		msg := "account cannot run Claude Code"
		if a.Engine == EngineCodex {
			msg = "account cannot run codex"
		}
		if e.Error != nil {
			msg = *e.Error
		}
		return KindUnusable, "UNAVAILABLE: " + msg
	}
	v := viewOf(e, now)
	if !v.measured {
		s := "no data"
		if e.Error != nil && *e.Error != "" {
			s += " — measurement failed: " + *e.Error
		}
		return KindNoData, s
	}
	failed := ""
	if e.Error != nil && *e.Error != "" {
		failed = " — last measurement FAILED: " + *e.Error
	}
	for _, key := range []string{"week", "session"} {
		if pctOr0(v.win(key).pct) >= 100 {
			return KindFull, "UNAVAILABLE: " + key + " 100%" + failed
		}
	}
	var over []string
	for _, key := range []string{"session", "week"} {
		if pctOr0(v.win(key).pct) >= float64(a.threshold(key)) {
			over = append(over, key)
		}
	}
	if len(over) > 0 && a.Hard {
		return KindOverHard, "over threshold: " + strings.Join(over, ", ") + " (hard)" + failed
	}
	if len(over) > 0 {
		return KindOver, "over threshold: " + strings.Join(over, ", ") + failed
	}
	return KindOK, "available" + failed
}

// blockedUntil is when a full or over-a-hard-threshold account gets its room back: the latest
// reset among the windows that block it. ok is false when a reset time is unknown.
func blockedUntil(a Account, e Entry, now int64) (float64, bool) {
	v := viewOf(e, now)
	var resets []*Num
	for _, key := range []string{"session", "week"} {
		limit := 100
		if a.Hard {
			limit = a.threshold(key)
		}
		if w := v.win(key); pctOr0(w.pct) >= float64(limit) {
			resets = append(resets, w.reset)
		}
	}
	if len(resets) == 0 {
		return 0, false
	}
	latest := 0.0
	for _, r := range resets {
		if r == nil || !r.Truthy() {
			return 0, false
		}
		latest = max(latest, r.Float64())
	}
	return latest, true
}

// numbers is "session 24%, week 60%", or "week 60%" when the panel had no session limit.
func numbers(v view) string {
	s := ""
	if v.session.pct != nil {
		s = "session " + v.session.pct.String() + "%, "
	}
	week := "None"
	if v.week.pct != nil {
		week = v.week.pct.String()
	}
	return s + "week " + week + "%"
}

func isFresh(c *Conf, e Entry, now int64) bool {
	return e.Measured && float64(now)-e.MeasuredAt.Float64() <= float64(c.MaxAge*60)
}

// Ranked is an account a new drone may take, with the reason the human reads.
type Ranked struct {
	Name   string
	Reason string
}

// Rank is the accounts a new drone may take, best first. One ranking serves the pick and the table's
// SELECTED mark, so the two cannot disagree on the same stored numbers.
// Measured within max_age: under the threshold by priority, then over it and not hard, by
// priority (last resort). Behind them the accounts without a fresh measurement (blind): by
// priority those last seen under their threshold or never measured, then those last seen over
// it. Usage only grows inside a window, so an old "over" is still over and an old "full" is
// still full, while an old "available" is a guess. Never: disabled, unusable, full, over a hard
// threshold.
func Rank(c *Conf, cache *Cache, now int64) []Ranked {
	var below, lastResort, blind, blindOver []Ranked
	var passed []string
	for _, a := range c.Accounts {
		e := cache.Get(a.Name)
		kind, text := status(a, e, now)
		v := viewOf(e, now)
		nums := numbers(v)
		head := fmt.Sprintf("prio %d", a.Prio)
		ahead := ""
		if len(passed) > 0 {
			ahead = "; passed over: " + strings.Join(passed, ", ")
		}
		state, _, _ := strings.Cut(text, " — ")
		switch {
		case kind == KindNoData || (kind == KindOK || kind == KindOver) && !isFresh(c, e, now):
			why := text
			if kind != KindNoData {
				why = fmt.Sprintf("last measured %s ago (%s)", age(float64(now)-v.measuredAt.Float64()), nums)
			}
			r := Ranked{a.Name, fmt.Sprintf("BLIND — no fresh usage data: %s; %s%s", why, head, ahead)}
			if kind == KindOver {
				blindOver = append(blindOver, r)
				state += ", stale"
			} else {
				blind = append(blind, r)
				state = "no fresh usage data"
			}
		case kind == KindOK:
			below = append(below, Ranked{a.Name, fmt.Sprintf("%s, %s, under its threshold (%s)%s", head, nums, a.limits(), ahead)})
			continue // taken in its turn, so never "passed over"
		case kind == KindOver:
			lastResort = append(lastResort, Ranked{a.Name, fmt.Sprintf("LAST RESORT — no account is under its threshold; %s, %s, "+
				"its threshold (%s) is not hard%s", head, nums, a.limits(), ahead)})
		}
		passed = append(passed, fmt.Sprintf("%s (%s)", a.Name, state))
	}
	out := append(below, lastResort...)
	out = append(out, blind...)
	return append(out, blindOver...)
}

// Room says whether the account a drone runs on still has room for it, and why. A drone leaves
// its account only on evidence: an account outside accounts.conf, or one without a measurement,
// keeps it.
func Room(c *Conf, cache *Cache, name string, now int64) (bool, string) {
	a, ok := c.Find(name)
	if !ok {
		return true, name + " is not in accounts.conf"
	}
	e := cache.Get(name)
	kind, text := status(a, e, now)
	if kind == KindNoData {
		return true, text
	}
	if kind != KindOK {
		state, _, _ := strings.Cut(text, " — ")
		return false, state
	}
	v := viewOf(e, now)
	measured := ""
	if !isFresh(c, e, now) {
		measured = fmt.Sprintf(", measured %s ago", age(float64(now)-v.measuredAt.Float64()))
	}
	return true, fmt.Sprintf("%s, under its threshold (%s)%s", numbers(v), a.limits(), measured)
}

// Refusal is the explanation when nothing is selectable: for every account what blocks it and
// when that ends, and which account gets room first.
func Refusal(c *Conf, cache *Cache, now int64) string {
	clock := func(t float64) string {
		return fmt.Sprintf("%s (in %s)", clockAt(t), until(t-float64(now)))
	}
	var lines []string
	first, firstName, have := 0.0, "", false
	for _, a := range c.Accounts {
		e := cache.Get(a.Name)
		kind, text := status(a, e, now)
		line := "  " + a.Name + ": " + text
		if kind == KindFull || kind == KindOverHard {
			if back, ok := blockedUntil(a, e, now); ok {
				if !have || back < first {
					first, firstName, have = back, a.Name, true
				}
				line += " — room again " + clock(back)
			}
		}
		lines = append(lines, line)
	}
	msg := "no account is selectable:\n" + strings.Join(lines, "\n")
	if have {
		msg += fmt.Sprintf("\nFirst to get room: %s, %s.", firstName, clock(first))
	}
	return msg + "\nWait for that reset, or force an account with --account NAME."
}

// age is an age as the table shows it: "<1 min", "47 min", "2h05m".
func age(sec float64) string {
	s := max(0, int64(sec))
	switch {
	case s < 60:
		return "<1 min"
	case s < 3600:
		return fmt.Sprintf("%d min", s/60)
	}
	return fmt.Sprintf("%dh%02dm", s/3600, s%3600/60)
}

// until is a time left: "3d4h", "4h28m", "12m".
func until(sec float64) string {
	s := max(0, int64(sec))
	d, h, m := s/86400, s%86400/3600, s%3600/60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd%dh", d, h)
	case h > 0:
		return fmt.Sprintf("%dh%02dm", h, m)
	}
	return fmt.Sprintf("%dm", m)
}
