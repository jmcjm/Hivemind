package slack

import (
	"fmt"
	"sort"
	"strings"

	"github.com/jmcjm/Hivemind/internal/pytext"
)

// letter is one letter to a front's coordinator.
type letter struct {
	Front, Subject, Body string
}

// decision is what one run does: the letters, then (once every letter is delivered) the markers
// and the thread state.
type decision struct {
	Letters []letter
	// Marks: key → the new marker, only the keys whose marker moves.
	Marks map[string]string
	// Threads is the next threads.txt.
	Threads string
}

// orderedMsgs keeps a key's new messages in the order keys first got one.
type orderedMsgs struct {
	order []string
	by    map[string][]*msg
}

func (o *orderedMsgs) get(k string) []*msg { return o.by[k] }
func (o *orderedMsgs) set(k string, ms []*msg) {
	if _, ok := o.by[k]; !ok {
		o.order = append(o.order, k)
	}
	o.by[k] = ms
}

// decide turns the checked answers into letters and the next state. Every key's marker moves to the
// newest ts its read returned, the owner's included, so the owner's own messages are not read again
// either. A ts more than tsAhead in the future is dropped with a line in the log: taken as a marker
// it would silence the conversation for years. A conversation without a marker gets one (its newest
// ts, or the moment the run began when that is later) and no letter for what was there before the
// run; a key whose marker was dropped is reported from the start.
//
// The replies found in a conversation's threads go into that conversation's letter, each with its
// thread's ts and how the parent begins: one letter per conversation and front, however many
// threads moved. A thread reply also sent to the conversation is listed once, as the reply.
func decide(p, p2 *plan, ans, ans2 []*result, limit float64, logf func(string, ...any)) decision {
	who := map[string]string{}
	for _, t := range p.Tasks {
		who[t.Key] = t.Who
	}
	began := p.Now
	newest := map[string]string{}
	for k, v := range p.Last {
		newest[k] = v
	}
	fresh := &orderedMsgs{by: map[string][]*msg{}}
	for _, r := range ans {
		k := r.Key
		if _, ok := who[k]; !ok || !r.OK {
			continue
		}
		_, hasLast := p.Last[k]
		first := !hasLast && !p.Reset[k]
		seen := fts(orDefault(p.Last, k, "0"))
		var list []*msg
		for _, m := range r.Messages {
			t := fts(m.TS)
			if t > limit {
				logf("%s: ts %s is in the future — ignored", k, m.TS)
				continue
			}
			if t <= seen {
				continue
			}
			if t > fts(orDefault(newest, k, "0")) {
				newest[k] = m.TS
			}
			if first && t <= began {
				continue
			}
			if m.User == p.Self {
				continue
			}
			list = append(list, m)
		}
		// A first read lists only the parents of threads among the older messages: the marker is
		// at least the moment the run began, so nothing written before is mailed later.
		if v, ok := newest[k]; !ok || (first && fts(v) < began) {
			newest[k] = fixed6(began)
		}
		if first {
			logf("first read of %s (%s): marker set, earlier messages not mailed", who[k], k)
		}
		fresh.set(k, list)
	}

	// The threads found in the conversations: replies newer than the thread's baseline, not the
	// owner's.
	newestReply := map[string]*string{}
	var newestReplyOrder []string
	setReply := func(k string, v *string) {
		if _, ok := newestReply[k]; !ok {
			newestReplyOrder = append(newestReplyOrder, k)
		}
		newestReply[k] = v
	}
	read2 := map[string]bool{}
	for _, r := range ans2 {
		k := r.Key
		base, ok := p2.Last[k]
		if !ok || !r.OK {
			continue
		}
		read2[k] = true
		parts := strings.SplitN(k, "-", 3)
		ch, tts := parts[1], parts[2]
		var parent *msg
		for _, m := range r.Messages {
			if fts(m.TS) == fts(tts) {
				parent = m
				break
			}
		}
		parentText := ""
		if parent != nil {
			parentText = clipDots(parent.Text, 60)
		}
		var hot *string
		tt, _ := nts(tts)
		b, _ := nts(base)
		for _, m := range r.Messages {
			if fts(m.TS) > limit {
				logf("%s: ts %s is in the future — ignored", k, m.TS)
				continue
			}
			t, ok := nts(m.TS)
			if !ok || t.cmp(tt) == 0 {
				continue
			}
			if hot == nil || tsLess(*hot, m.TS) {
				s := m.TS
				hot = &s
			}
			if t.cmp(b) <= 0 || m.User == p.Self {
				continue
			}
			var kept []*msg
			for _, x := range fresh.get(ch) {
				if xk, ok := tsKey(x.TS); !ok || xk != t.key() {
					kept = append(kept, x)
				}
			}
			cp := *m
			cp.InThread, cp.Thread, cp.Parent = true, tts, parentText
			fresh.set(ch, append(kept, &cp))
		}
		setReply(ch+"-"+tts, hot)
	}

	// The messages the reader skipped: one note per conversation and front, without their text,
	// and the marker of every key whose read holds one moved past it like past a message mailed. The
	// note goes once, under the first such key. One listed by either reader under any key was not
	// skipped.
	listed := map[string]bool{}
	for _, a := range [][]*result{ans, ans2} {
		for _, r := range a {
			if !r.OK {
				continue
			}
			for _, m := range r.Messages {
				if k, ok := tsKey(m.TS); ok {
					listed[k] = true
				}
			}
		}
	}
	type note struct{ ts, author, where string }
	type noteKey struct{ conv, front string }
	noted := map[string]bool{}
	skipped := map[noteKey][]note{}
	var skippedOrder []noteKey
	for _, a := range [][]*result{ans, ans2} {
		for _, r := range a {
			k := r.Key
			_, inWho := who[k]
			_, inBase := p2.Last[k]
			if !r.OK || (!inWho && !inBase) {
				continue
			}
			for _, m := range r.New {
				t, ok := nts(m.TS)
				if !ok || listed[t.key()] || fts(m.TS) > limit {
					continue
				}
				var convKey, where string
				if inBase {
					parts := strings.SplitN(k, "-", 3)
					ch, tts := parts[1], parts[2]
					if hot := newestReply[ch+"-"+tts]; hot == nil || tsLess(*hot, m.TS) {
						s := m.TS
						setReply(ch+"-"+tts, &s)
					}
					convKey, where = ch, ", thread "+tts
				} else {
					if fts(m.TS) > fts(orDefault(newest, k, "0")) {
						newest[k] = m.TS
					}
					convKey = k
					if strings.HasPrefix(k, threadPrefix) {
						where = ", thread " + strings.SplitN(k, "-", 3)[2]
					}
				}
				if noted[t.key()] {
					continue
				}
				noted[t.key()] = true
				channel := channelOf(convKey)
				author := m.UserName
				if author == "" {
					author = m.User
				}
				logf("%s: the reader skipped message %s from %s — a note mailed, read it in Slack", k, m.TS, author)
				front := p.TFront[convKey]
				if front == "" {
					front = orDefault(p.DFront, convKey, "default")
				}
				nk := noteKey{convKey, front}
				if _, ok := skipped[nk]; !ok {
					skippedOrder = append(skippedOrder, nk)
				}
				skipped[nk] = append(skipped[nk], note{m.TS, author, "channel " + channel + where})
			}
		}
	}
	var out []letter
	for _, nk := range skippedOrder {
		notes := skipped[nk]
		name := convName(who, nk.conv, "")
		what := fmt.Sprintf("%d messages, read them", len(notes))
		if len(notes) == 1 {
			what = fmt.Sprintf("message %s from %s, read it", notes[0].ts, notes[0].author)
		}
		body := []string{"The reader listed these messages under no conversation, so their text was not copied:"}
		for _, n := range notes {
			body = append(body, fmt.Sprintf("[%s] %s — %s, ts %s", localMinute(fts(n.ts)), n.author, n.where, n.ts))
		}
		out = append(out, letter{nk.front, clean(fmt.Sprintf("SLACK: %s — the reader skipped %s in Slack", name, what)), clean(strings.Join(body, "\n"))})
	}

	for _, k := range fresh.order {
		ms := fresh.get(k)
		if len(ms) == 0 {
			continue
		}
		sort.SliceStable(ms, func(i, j int) bool { return fts(ms[i].TS) < fts(ms[j].TS) })
		// One letter per front the conversation's new messages belong to: a thread line's front is
		// its line's, a conversation's with a front on its dm line that one, any other message's
		// the one the reader named when that front exists, else the default one.
		groups := map[string][]*msg{}
		var order []string
		for _, m := range ms {
			var front string
			switch {
			case strings.HasPrefix(k, threadPrefix):
				front = orDefault(p.TFront, k, "default")
			case p.DFront[k] != "":
				front = p.DFront[k]
			default:
				front = m.Front
				if _, ok := p.Fronts[front]; !ok {
					front = "default"
				}
			}
			if _, ok := groups[front]; !ok {
				order = append(order, front)
			}
			groups[front] = append(groups[front], m)
		}
		for _, front := range order {
			ms := groups[front]
			last := ms[len(ms)-1]
			channel := channelOf(k)
			// Named as the conf names the conversation, never after an author the reader names; a
			// thread in one not watched after the author of its newest message as Slack's answer
			// gives it, else its channel id.
			name := convName(who, k, clipDots(last.SlackName, 40))
			threaded := strings.HasPrefix(k, threadPrefix) || last.InThread
			th := ""
			if threaded {
				th = " (thread)"
			}
			subject := pytext.RStrip(fmt.Sprintf("SLACK: %s%s %s", name, th, clipDots(last.Text, 70)))
			var body []string
			for _, m := range ms {
				where := ""
				switch {
				case strings.HasPrefix(k, threadPrefix):
					where = ", thread " + strings.SplitN(k, "-", 3)[2]
				case m.InThread:
					where = ", thread " + m.Thread
					if m.Parent != "" {
						where += " (\"" + m.Parent + "\")"
					}
				}
				text := m.Text
				if text == "" {
					text = "(the reader did not copy the text — read it in Slack)"
				}
				body = append(body, fmt.Sprintf("[%s] %s — channel %s, ts %s%s", localMinute(fts(m.TS)), m.author(), channel, m.TS, where)+"\n"+text)
			}
			out = append(out, letter{front, clean(subject), clean(strings.Join(body, "\n\n"))})
		}
	}

	marks := map[string]string{}
	for k, v := range newest {
		if old, ok := p.Last[k]; !ok || old != v {
			marks[k] = v
		}
	}

	// The threads' next state: CHECKED moves to the start of this run for a conversation read now
	// whose due threads were all read; SEEN of a thread read now to its newest reply (the owner's
	// included) or the moment the thread reads began, the later of the two — not kept when CHECKED
	// moved and no reply is newer than it. A SEEN no newer than its conversation's CHECKED, and the
	// state of conversations no longer watched, are dropped.
	watched := map[string]bool{}
	for _, t := range p.Tasks {
		if t.Tool == toolChannel {
			watched[t.Channel] = true
		}
	}
	checked := map[string]string{}
	for ch, v := range p.Checked {
		if watched[ch] {
			checked[ch] = v
		}
	}
	seen := map[string]string{}
	for k, v := range p.Seen {
		ch, _, _ := strings.Cut(k, "-")
		if watched[ch] {
			seen[k] = v
		}
	}
	now6 := fixed6(began)
	for _, r := range ans {
		ch := r.Key
		if !watched[ch] || !r.OK {
			continue
		}
		c := p2.Conv[ch]
		if c == nil {
			c = &conv{}
		}
		if _, ok := checked[ch]; !ok {
			logf("first thread check of %s (%s): its threads are watched from now on", who[ch], ch)
			checked[ch] = now6
		} else if c.Deferred == 0 && allIn(c.Due, read2) {
			checked[ch] = now6
		}
	}
	for _, k := range newestReplyOrder {
		x := newestReply[k]
		ch, _, _ := strings.Cut(k, "-")
		if checked[ch] == now6 && (x == nil || !tsLess(checked[ch], *x)) {
			continue
		}
		v := p2.ReadFrom
		if x != nil && !tsLess(*x, p2.ReadFrom) {
			v = *x
		}
		old, ok := seen[k]
		if !ok || fts(v) > fts(old) {
			seen[k] = v
		}
	}
	var lines []string
	for _, ch := range sortedKeys(checked) {
		lines = append(lines, "CHECKED "+ch+" "+checked[ch]+"\n")
	}
	for _, k := range sortedKeys(seen) {
		ch, _, _ := strings.Cut(k, "-")
		c := -1.0
		if v, ok := checked[ch]; ok {
			c = fts(v)
		}
		if fts(seen[k]) > c {
			lines = append(lines, "SEEN "+k+" "+seen[k]+"\n")
		}
	}
	return decision{Letters: out, Marks: marks, Threads: strings.Join(lines, "")}
}

func orDefault(m map[string]string, k, def string) string {
	if v, ok := m[k]; ok {
		return v
	}
	return def
}

// channelOf is the channel of a key: a THREAD- key's second part, else the key itself.
func channelOf(k string) string {
	if strings.HasPrefix(k, threadPrefix) {
		return strings.SplitN(k, "-", 3)[1]
	}
	return k
}

// convName is how a letter names the conversation of key k: as the conf names it; a thread line in
// a conversation the conf does not name after fallback, else its channel id.
func convName(who map[string]string, k, fallback string) string {
	if w := who[k]; w != "thread" {
		return w
	}
	ch := channelOf(k)
	if w := who[ch]; w != "" {
		return w
	}
	if fallback != "" {
		return fallback
	}
	return ch
}

func allIn(keys []string, set map[string]bool) bool {
	for _, k := range keys {
		if !set[k] {
			return false
		}
	}
	return true
}
