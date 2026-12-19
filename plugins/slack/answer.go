package slack

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/internal/pytext"
)

// msg is one message of a reader's answer.
type msg struct {
	User        string `json:"user"`
	UserName    string `json:"user_name,omitempty"` // "" when not given
	TS          string `json:"ts"`
	Text        string `json:"text"` // "" when not copied
	Front       string `json:"front,omitempty"`
	ReplyCount  int    `json:"reply_count,omitzero"` // > 0 only for a message that heads a thread
	LatestReply string `json:"latest_reply,omitempty"`
	// Set by the watch, never taken from the reader.
	SlackName string `json:"slack_name,omitempty"` // the author's name as Slack's own answer to the key's read gives it
	InThread  bool   `json:"-"`                    // a reply found in a thread of a watched conversation
	Thread    string `json:"-"`                    // its thread's ts
	Parent    string `json:"-"`                    // how the thread's parent begins
}

// author is the name a letter gives the author.
func (m *msg) author() string {
	if m.UserName != "" {
		return m.UserName
	}
	return m.User
}

// skippedMsg is a message Slack's answer holds and the reader did not list.
type skippedMsg struct {
	TS       string `json:"ts"`
	User     string `json:"user"`
	UserName string `json:"user_name"`
}

// result is the answer for one key.
type result struct {
	Key      string       `json:"key"`
	OK       bool         `json:"ok"`
	Error    string       `json:"error,omitempty"`
	Messages []*msg       `json:"messages"`
	New      []skippedMsg `json:"skipped,omitempty"` // what Slack's answer holds that is new and not the owner's (checked sessions)
}

func get(v *pyjson.Value, name string) *pyjson.Value {
	x, _ := v.Get(name)
	return x
}

// pystr is str(d.get(name, def)) of Python, with def given as the text it would print.
func pystr(v *pyjson.Value, name, missing string) string {
	x, ok := v.Get(name)
	if !ok {
		return missing
	}
	return x.PyStr()
}

// orEmpty is str(d.get(name) or ”).
func orEmpty(v *pyjson.Value, name string) string {
	x, ok := v.Get(name)
	if !ok || !x.Truthy() {
		return ""
	}
	return x.PyStr()
}

func truthy(v *pyjson.Value, name string) bool {
	x, ok := v.Get(name)
	return ok && x.Truthy()
}

func parseMsg(v *pyjson.Value) *msg {
	m := &msg{
		User:        pystr(v, "user", "None"),
		UserName:    orEmpty(v, "user_name"),
		TS:          pystr(v, "ts", ""),
		Text:        orEmpty(v, "text"),
		Front:       pytext.Strip(orEmpty(v, "front")),
		LatestReply: orEmpty(v, "latest_reply"),
	}
	if rc, ok := v.Get("reply_count"); ok && rc.Kind == pyjson.Number && !strings.ContainsAny(rc.Num, ".eE") {
		var n int
		if _, err := fmt.Sscan(rc.Num, &n); err == nil {
			m.ReplyCount = n
		}
	}
	return m
}

// parseResults reads the results of an answer: the ones for a key of the plan. Members a reader
// adds of its own are not kept.
func parseResults(s *pyjson.Value, p *plan) []*result {
	var out []*result
	for _, r := range get(s, "results").Arr {
		if r.Kind != pyjson.Object {
			continue
		}
		k := get(r, "key")
		if k == nil || k.Kind != pyjson.String || !p.hasTask(k.Str) {
			continue
		}
		res := &result{Key: k.Str, OK: truthy(r, "ok"), Error: orEmpty(r, "error")}
		if ms := get(r, "messages"); ms != nil && ms.Kind == pyjson.Array {
			for _, m := range ms.Arr {
				if m.Kind == pyjson.Object {
					res.Messages = append(res.Messages, parseMsg(m))
				}
			}
		}
		out = append(out, res)
	}
	return out
}

// loadEvents reads a reader's output: one JSON object (a bare answer), or the events of a
// stream-json session, one per line. nil when there is no usable JSON in it.
func loadEvents(b []byte) []*pyjson.Value {
	if v, err := pyjson.Decode(b); err == nil {
		if v.Kind == pyjson.Object {
			return []*pyjson.Value{v}
		}
		return nil
	}
	var ev []*pyjson.Value
	for _, line := range pytext.SplitLines(string(b)) {
		if v, err := pyjson.Decode([]byte(line)); err == nil && v.Kind == pyjson.Object {
			ev = append(ev, v)
		}
	}
	return ev
}

// read is one tool call a session made.
type read struct {
	Tool string
	Args *pyjson.Value
	ID   string
}

// header is a message's header in Slack's answer to a read: '=== Message from <name> (<user id>)
// at <time> ===' in a conversation's, 'From: <name> (<user id>)' and 'Time:' under '=== THREAD
// PARENT MESSAGE ===' or '--- Reply N of M ---' in a thread's; 'Message TS: <ts>' next. Only at the
// start of a line of the decoded answer: there every line of a message's text starts with '>', so
// no text poses as a header.
var header = regexp.MustCompile(`(?m)^(?:=== Message from (.+) \(([UW][A-Z0-9]+)\) at [^\n]* ===|` +
	`(?:=== THREAD PARENT MESSAGE ===|--- Reply \d+ of \d+ ---)[ \t]*\nFrom: (.+) \(([UW][A-Z0-9]+)\)[ \t]*\nTime: [^\n]*)` +
	`[ \t]*\nMessage TS: (\d+\.\d+)[ \t]*$`)

var (
	stampLine = regexp.MustCompile(`(?m)^Message TS: (\d+\.\d+)[ \t]*$`)
	anyStamp  = regexp.MustCompile(`\d+\.\d+`)
	email     = regexp.MustCompile(`\s*<[^>]*>`)
	unsafeRE  = regexp.MustCompile(`[^A-Za-z0-9]`)
)

type who struct{ User, Name, TS string }

// session is a checked recorded session: its reads and Slack's answers to them.
type session struct {
	reads []read
	raw   map[string]string // tool_use id → Slack's answer as it came
	text  map[string]string // tool_use id → the decoded 'messages' text of that answer
}

// readsOf are the ids of the reads made for a task: its tool, channel and thread, and a start that
// covers its marker.
func (s *session) readsOf(t task) []string {
	var ids []string
	for _, r := range s.reads {
		if r.Tool != t.Tool || pystr(r.Args, "channel_id", "None") != t.Channel {
			continue
		}
		if t.Tool == toolThread && !sameTS(pystr(r.Args, "message_ts", "None"), t.MessageTS) {
			continue
		}
		if t.Oldest != "" {
			// A read from 'given' covers the marker when it starts no later (none: from the newest
			// back, as a read with 'oldest' does); a later start skips the messages in between.
			if g, ok := r.Args.Get("oldest"); ok && g.Kind != pyjson.Null {
				if !(tsLess(g.PyStr(), t.Oldest) || sameTS(g.PyStr(), t.Oldest)) {
					continue
				}
			}
		}
		ids = append(ids, r.ID)
	}
	return ids
}

// headers are the messages in the answers to these reads by ts: the first header of each.
func (s *session) headers(ids []string) map[string]who {
	got := map[string]who{}
	for _, i := range ids {
		for _, m := range header.FindAllStringSubmatch(s.text[i], -1) {
			t, ok := nts(m[5])
			if !ok {
				continue
			}
			if _, seen := got[t.key()]; seen {
				continue
			}
			u, n := m[2], m[1]
			if u == "" {
				u, n = m[4], m[3]
			}
			got[t.key()] = who{User: u, Name: pytext.Strip(email.ReplaceAllString(n, "")), TS: m[5]}
		}
	}
	return got
}

// stamps are the ts of the messages in the answers to these reads: each header's 'Message TS:'
// line, whoever wrote the message (an app's id is not a user's); any number of the raw answers when
// no answer decoded into headers (a format this does not know). A ts quoted in a message's text is
// not one.
func (s *session) stamps(ids []string) map[string]bool {
	got := map[string]bool{}
	for _, i := range ids {
		for _, m := range stampLine.FindAllStringSubmatch(s.text[i], -1) {
			if t, ok := nts(m[1]); ok {
				got[t.key()] = true
			}
		}
	}
	if len(got) > 0 {
		return got
	}
	for _, i := range ids {
		for _, x := range anyStamp.FindAllString(s.raw[i], -1) {
			if t, ok := nts(x); ok {
				got[t.key()] = true
			}
		}
	}
	return got
}

func tsKey(s string) (string, bool) {
	t, ok := nts(s)
	if !ok {
		return "", false
	}
	return t.key(), true
}

// checkAnswer judges a reader's output against its plan. A run where nothing was really read is a
// failure, not silence: why says what failed, empty when the answer is usable. For a recorded
// session it checks that the Slack server connected and which reads were made; a key answered
// with ok but without its read call is turned into a failed read (an answer without a read is made
// up, and its ts must not move a marker). denied gets the tools the session was refused.
func checkAnswer(p *plan, out ReadResult, logf func(string, ...any)) (res []*result, denied []string, why string) {
	ev := loadEvents(out.Output)
	if ev == nil {
		return nil, nil, "reader gave no usable JSON"
	}
	s := ev[len(ev)-1]
	var sess *session
	if out.Session {
		var d *pyjson.Value
		for i := len(ev) - 1; i >= 0; i-- {
			if pystr(ev[i], "type", "None") == "result" {
				d = ev[i]
				break
			}
		}
		if d == nil {
			return nil, nil, "reader gave no result (the session ended before its answer)"
		}
		if den, ok := d.Get("permission_denials"); ok && den.Truthy() && den.Kind == pyjson.Array {
			set := map[string]bool{}
			for _, x := range den.Arr {
				name := "?"
				if x.Kind == pyjson.Object {
					if n := orEmpty(x, "tool_name"); n != "" {
						name = n
					}
				}
				set[name] = true
			}
			denied = sortedKeys(set)
		}
		if truthy(d, "is_error") {
			sub := orEmpty(d, "subtype")
			if sub == "" {
				sub = "?"
			}
			return nil, denied, pytext.Strip(fmt.Sprintf("reader reported an error: %s %s", sub, orEmpty(d, "api_error_status")))
		}
		for _, e := range ev {
			if pystr(e, "type", "None") != "system" || pystr(e, "subtype", "None") != "init" {
				continue
			}
			status := "not configured"
			for _, x := range get(e, "mcp_servers").Arr {
				if x.Kind == pyjson.Object && unsafeRE.ReplaceAllString(pystr(x, "name", ""), "_") == slackServer {
					status = orEmpty(x, "status")
					if status == "" {
						status = "?"
					}
					break
				}
			}
			// pending: still connecting; the reads below decide.
			if status != "connected" && status != "pending" {
				return nil, denied, fmt.Sprintf("the Slack MCP server is %s — is the slack plugin logged in (/mcp)?", status)
			}
			break
		}
		sess = &session{raw: map[string]string{}, text: map[string]string{}}
		for _, e := range ev {
			typ := pystr(e, "type", "None")
			message := get(e, "message")
			if (typ != "assistant" && typ != "user") || message == nil || message.Kind != pyjson.Object {
				continue
			}
			for _, c := range get(message, "content").Arr {
				if c.Kind != pyjson.Object {
					continue
				}
				ctype := pystr(c, "type", "None")
				name := pystr(c, "name", "")
				if typ == "assistant" && ctype == "tool_use" && strings.HasPrefix(name, slackTool) {
					args := get(c, "input")
					if args == nil || args.Kind != pyjson.Object {
						args = pyjson.NewObject()
					}
					id := "\x00no id" // matches no tool_result
					if x := get(c, "id"); x != nil && x.Kind == pyjson.String {
						id = x.Str
					}
					sess.reads = append(sess.reads, read{Tool: strings.TrimPrefix(name, slackTool), Args: args, ID: id})
					continue
				}
				id := get(c, "tool_use_id")
				if typ != "user" || ctype != "tool_result" || id == nil || id.Kind != pyjson.String {
					continue
				}
				var parts []string
				if body := get(c, "content"); body != nil && body.Kind == pyjson.Array {
					for _, x := range body.Arr {
						if x.Kind == pyjson.Object {
							parts = append(parts, orEmpty(x, "text"))
						} else {
							parts = append(parts, x.PyStr())
						}
					}
				} else if body != nil && body.Kind == pyjson.Object {
					// Python's str() of a dict is no JSON: its numbers count, its text does not decode.
					sess.raw[id.Str] += " " + body.PyStr()
					continue
				} else if body != nil && body.Truthy() {
					parts = []string{body.PyStr()}
				} else {
					parts = []string{""}
				}
				sess.raw[id.Str] += " " + strings.Join(parts, " ")
				for _, part := range parts {
					j, err := pyjson.Decode([]byte(part))
					if err != nil || j.Kind != pyjson.Object {
						continue
					}
					if ms := get(j, "messages"); ms != nil && ms.Kind == pyjson.String {
						sess.text[id.Str] += "\n" + ms.Str
					}
				}
			}
		}
		if len(sess.reads) == 0 {
			return nil, denied, fmt.Sprintf("the reader made no Slack read (num_turns=%s) — is the Slack MCP server connected?", pystr(d, "num_turns", "None"))
		}
		so, ok := d.Get("structured_output")
		if !ok || so.Kind == pyjson.Null {
			r := orEmpty(d, "result")
			i, j := strings.Index(r, "{"), strings.LastIndex(r, "}")
			if i < 0 || j < 0 {
				return nil, denied, "reader gave no usable JSON"
			}
			v, err := pyjson.Decode([]byte(r[i:max(i, j+1)]))
			if err != nil {
				return nil, denied, "reader gave no usable JSON"
			}
			so = v
		}
		s = so
	}
	if s == nil || s.Kind != pyjson.Object {
		return nil, denied, "reader gave no usable JSON"
	}
	if rs, ok := s.Get("results"); !ok || rs.Kind != pyjson.Array {
		return nil, denied, "reader gave no usable JSON"
	}
	res = parseResults(s, p)
	names := map[string]map[string]who{}
	if sess != nil {
		there := map[string]map[string]bool{}
		var order []string
		for _, r := range res {
			if !r.OK {
				continue
			}
			t, _ := p.task(r.Key)
			ids := sess.readsOf(t)
			if len(ids) == 0 {
				r.OK, r.Error, r.Messages = false, "answered without calling its read tool with its arguments", nil
				continue
			}
			if _, seen := there[r.Key]; !seen {
				order = append(order, r.Key)
			}
			there[r.Key] = sess.stamps(ids)
			names[r.Key] = sess.headers(ids)
		}
		// Which messages belong to a key is Slack's answer to the key's own read, not the reader's
		// copy: a reader has listed the replies of one thread under another and a reply from one
		// conversation under another. A message whose ts is not in that answer leaves the key, and
		// goes under every other key whose read returned it, as a correct reader would have listed
		// it: dropped, a new reply would be lost for good once its own key's marker moves past it.
		// Only a message no read returned is dropped.
		type strayMsg struct {
			key string
			m   *msg
		}
		var stray []strayMsg
		home := map[string]*result{}
		for _, r := range res {
			set, ok := there[r.Key]
			if !ok {
				continue
			}
			var keep []*msg
			for _, m := range r.Messages {
				if k, ok := tsKey(m.TS); ok && set[k] {
					keep = append(keep, m)
				} else {
					stray = append(stray, strayMsg{r.Key, m})
				}
			}
			r.Messages = keep
			home[r.Key] = r
		}
		dropped := map[string]int{}
		var droppedOrder []string
		for _, x := range stray {
			k, valid := tsKey(x.m.TS)
			var to []string
			for _, k2 := range order {
				if k2 != x.key && valid && there[k2][k] {
					to = append(to, k2)
				}
			}
			for _, k2 := range to {
				listed := false
				for _, y := range home[k2].Messages {
					if yk, ok := tsKey(y.TS); ok && yk == k {
						listed = true
					}
				}
				if listed {
					continue
				}
				cp := *x.m
				home[k2].Messages = append(home[k2].Messages, &cp)
				logf("%s: message %s the reader listed is in Slack's answer to %s, not to its own read — moved there", x.key, x.m.TS, k2)
			}
			if len(to) == 0 {
				if dropped[x.key] == 0 {
					droppedOrder = append(droppedOrder, x.key)
				}
				dropped[x.key]++
			}
		}
		for _, k := range droppedOrder {
			logf("%s: %d message(s) the reader listed are not in Slack's answer to any read — dropped", k, dropped[k])
		}
		// A message newer than its key's marker, not the owner's (nor, in a thread, its parent),
		// that Slack's answer to the key's read holds: if neither reader listed it under any key it
		// was skipped, and the watch mails a note that it is there. A read for a marker only (no
		// marker yet, or a dropped one) skips nothing.
		for _, r := range res {
			if _, ok := there[r.Key]; !ok {
				continue
			}
			b, ok := nts(p.Last[r.Key])
			if _, has := p.Last[r.Key]; !has || !ok {
				continue
			}
			t, _ := p.task(r.Key)
			parent, hasParent := nts(t.MessageTS)
			hs := names[r.Key]
			keys := make([]string, 0, len(hs))
			for k := range hs {
				keys = append(keys, k)
			}
			sort.Slice(keys, func(i, j int) bool {
				a, _ := nts(hs[keys[i]].TS)
				c, _ := nts(hs[keys[j]].TS)
				return a.cmp(c) < 0
			})
			for _, k := range keys {
				h := hs[k]
				x, _ := nts(h.TS)
				if x.cmp(b) > 0 && h.User != p.Self && !(hasParent && x.cmp(parent) == 0) {
					r.New = append(r.New, skippedMsg{TS: h.TS, User: h.User, UserName: h.Name})
				}
			}
		}
	}
	// The author's name as Slack's answer to the key's own read gives it, for a letter whose
	// conversation the conf does not name.
	for _, r := range res {
		for _, m := range r.Messages {
			m.SlackName = ""
			if k, ok := tsKey(m.TS); ok {
				m.SlackName = names[r.Key][k].Name
			}
		}
	}
	anyOK := false
	for _, r := range res {
		anyOK = anyOK || r.OK
	}
	if !anyOK {
		first := ""
		for _, r := range res {
			if e := pytext.Strip(r.Error); !r.OK && e != "" {
				first = e
				break
			}
		}
		if first == "" {
			first = "no result for any conversation"
		}
		n := map[string]bool{}
		for _, t := range p.Tasks {
			n[t.Key] = true
		}
		return res, denied, fmt.Sprintf("every read failed (%d of %d answered): %s", len(res), len(n), first)
	}
	return res, denied, ""
}
