package slack

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/pytext"
)

// Threads answered in the watched conversations are found without a THREAD- line. Slack lists a
// thread under its parent only, at the parent's ts ('Thread: N replies (latest: <date time zone>)'),
// so a conversation is read from threadLookback back. A thread whose latest reply is newer than what
// was seen of it is due: a second reader reads it, at most threadsMax a run, the newest first; the
// rest wait (the conversation's CHECKED does not move until every due thread of it was read).

var shownRE = regexp.MustCompile(`^[` + pytext.SpaceClass + `]*(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2})(?::(\d{2}))?[` + pytext.SpaceClass + `]*([^` + pytext.SpaceClass + `]*)[` + pytext.SpaceClass + `]*$`)
var offsetRE = regexp.MustCompile(`^(?:UTC|GMT)?([+-])(\d{1,2})(?::?(\d{2}))?$`)

// latestSecond is the unix second a shown 'YYYY-MM-DD HH:MM[:SS] <zone>' stands for. A zone this
// machine's zone uses, UTC, GMT or an offset is exact; any other is taken as 14 h ahead of UTC (the
// latest any zone can be), so such a thread is read too often rather than missed.
func latestSecond(text string) (int64, bool) {
	m := shownRE.FindStringSubmatch(text)
	if m == nil {
		return 0, false
	}
	n := make([]int, 6)
	for i := range n {
		n[i], _ = strconv.Atoi(m[i+1])
	}
	y, mo, d, h, mi, s := n[0], n[1], n[2], n[3], n[4], n[5]
	zone := m[7]
	if y < 1 || mo < 1 || mo > 12 {
		return 0, false
	}
	naive := time.Date(y, time.Month(mo), d, h, mi, s, 0, time.UTC).Unix()
	switch strings.ToUpper(zone) {
	case "UTC", "GMT", "Z":
		return naive, true
	}
	if o := offsetRE.FindStringSubmatch(zone); o != nil {
		hh, _ := strconv.Atoi(o[2])
		mm, _ := strconv.Atoi(o[3])
		off := int64(hh*3600 + mm*60)
		if o[1] == "-" {
			off = -off
		}
		return naive - off, true
	}
	// The time as this machine's standard time, then as its summer time: the one whose moment
	// shows the zone named. (mktime with tm_isdst 0, then 1.)
	if zone != "" {
		for _, dst := range []bool{false, true} {
			if off, ok := localOffset(y, mo, dst); ok {
				t := naive - int64(off)
				if name, _ := time.Unix(t, 0).Local().Zone(); name == zone {
					return t, true
				}
			}
		}
	}
	return naive + 14*3600, true
}

// localOffset is the local zone's standard (dst false) or summer offset around a month.
func localOffset(y, mo int, dst bool) (int, bool) {
	for _, delta := range []int{0, 6, -6, 3, -3, 9, -9} {
		t := time.Date(y, time.Month(mo)+time.Month(delta), 15, 12, 0, 0, 0, time.Local)
		if t.IsDST() == dst {
			_, off := t.Zone()
			return off, true
		}
	}
	return 0, false
}

// threadPlan finds the threads to read in the conversations just read and makes the thread
// reader's plan. A conversation read for the first time (no CHECKED) has no due thread: that read
// only gives it its CHECKED. A thread with a THREAD- line is left to that line.
func threadPlan(p *plan, res []*result, readFrom float64, logf func(string, ...any)) *plan {
	manual := map[string]bool{}
	for _, k := range p.Manual {
		ch, t, _ := strings.Cut(k, "-")
		if x, ok := nts(t); ok {
			manual[ch+"\x00"+x.key()] = true
		}
	}
	who := map[string]string{}
	for _, t := range p.Tasks {
		if t.Tool == toolChannel {
			who[t.Key] = t.Who
		}
	}
	type due struct {
		up           int64
		ch, ts, base string
	}
	var dues []due
	p2 := &plan{Model: p.Model, Self: p.Self, Fronts: p.Fronts, DFront: p.DFront, Now: p.Now,
		Last: map[string]string{}, Reset: map[string]bool{}, Conv: map[string]*conv{}, ReadFrom: fixed6(readFrom)}
	for _, r := range res {
		ch := r.Key
		_, watched := who[ch]
		checked, hasChecked := p.Checked[ch]
		if !watched || !r.OK || !hasChecked {
			continue
		}
		if _, ok := p2.Conv[ch]; !ok {
			p2.ConvOrder = append(p2.ConvOrder, ch)
		}
		p2.Conv[ch] = &conv{Who: who[ch]}
		for _, m := range r.Messages {
			ts := pytext.Strip(m.TS)
			t, ok := nts(ts)
			zero, _ := nts("0")
			if m.ReplyCount <= 0 || !ok || t.cmp(zero) <= 0 || manual[ch+"\x00"+t.key()] {
				continue
			}
			up, ok := latestSecond(m.LatestReply)
			if !ok {
				logf("%s: thread %s has %d replies but no readable latest time — skipped", ch, ts, m.ReplyCount)
				continue
			}
			base := checked
			if s, ok := p.Seen[ch+"-"+ts]; ok && fts(s) > fts(checked) {
				base = s
			}
			// The shown time is cut to the second: the baseline's second may also hold a reply
			// written after it, so that second is due too (the read filters by the exact ts).
			if up >= int64(fts(base)) {
				dues = append(dues, due{up, ch, ts, base})
			}
		}
	}
	sort.SliceStable(dues, func(i, j int) bool { return dues[i].up > dues[j].up })
	keys := map[string]bool{}
	for _, d := range dues {
		k := autoPrefix + d.ch + "-" + d.ts
		if keys[k] {
			continue
		}
		keys[k] = true
		c := p2.Conv[d.ch]
		if len(p2.Tasks) >= threadsMax {
			c.Deferred++
			continue
		}
		p2.Tasks = append(p2.Tasks, task{Key: k, Who: who[d.ch], Tool: toolThread, Channel: d.ch, MessageTS: d.ts})
		p2.Last[k] = d.base
		c.Due = append(c.Due, k)
	}
	waiting := 0
	for _, c := range p2.Conv {
		waiting += c.Deferred
	}
	if waiting > 0 {
		logf("%d thread(s) due read now, %d wait for the next run (THREADS_MAX %d)", len(p2.Tasks), waiting, threadsMax)
	}
	return p2
}
