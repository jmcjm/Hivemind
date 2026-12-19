package clickupfake

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	errTokenInvalid = reply{401, `{"err":"Token invalid","ECODE":"OAUTH_025"}`}
	errRateLimit    = reply{429, `{"err":"Rate limit reached"}`}
	errInternal     = reply{500, `{"err":"Internal"}`}
	// ClickUp answers a task id nobody has with 401 OAUTH_027, not 404 (checked on the live API).
	errMissing   = reply{401, `{"err":"Team not authorized","ECODE":"OAUTH_027"}`}
	errNoStatus  = reply{400, `{"err":"Status does not exist","ECODE":"CRTSK_001"}`}
	errNoRoute   = reply{404, `{"err":"Route not found"}`}
	emptyPage    = reply{200, `{"tasks":[],"last_page":true}`}
	commentLimit = 40000
)

// request is one call past the faults, with what the routes need from it.
type request struct {
	method, path, query string
	data                string
	now                 string // milliseconds as a string, but whole seconds, as the bash fake's $(date +%s)000
}

// q gives the raw values of a query key, one per line, as `tr '&' '\n' | sed -n 's/^key=//p'`.
func (rq request) q(key string) string {
	var vs []string
	for _, p := range strings.Split(rq.query, "&") {
		if v, ok := strings.CutPrefix(p, key+"="); ok {
			vs = append(vs, v)
		}
	}
	return strings.Join(vs, "\n")
}

// unescape decodes a tag. The bash fake decoded only %20; a Go client escapes every byte it must,
// and in a query a space as "+", so the whole escape is decoded here.
func unescape(s string, query bool) string {
	var d string
	var err error
	if query {
		d, err = url.QueryUnescape(s)
	} else {
		d, err = url.PathUnescape(s)
	}
	if err != nil {
		return strings.ReplaceAll(s, "%20", " ")
	}
	return d
}

func (s *Server) dispatch(method, path, query, data, auth string) reply {
	rq := request{method: method, path: path, query: query, data: data}

	// edit: lines '<METHOD> <path glob> <task id> <jq filter>'. Every line matching this request
	// applies its filter to that task, as a change somebody made meanwhile, and goes.
	if s.nonEmpty("edit") {
		var left strings.Builder
		for _, line := range s.lines("edit") {
			f := fields(line, 4)
			task := filepath.Join(s.dir, "tasks", f[2]+".json")
			if f[0] == method && match(f[1], path) && isFile(task) {
				s.jqEdit(task, f[3])
			} else {
				left.WriteString(strings.Join(f, " ") + "\n")
			}
		}
		_ = os.WriteFile(s.file("edit"), []byte(left.String()), 0o644)
	}

	// fail: lines '<code|-> <count> <METHOD> <path glob>'. The first matching line with a count
	// left is hit and counted down; "-" lets the request through and spends the hit.
	if s.nonEmpty("fail") {
		hit := ""
		var rules strings.Builder
		for _, line := range s.lines("fail") {
			f := fields(line, 4)
			if n, err := strconv.Atoi(f[1]); hit == "" && err == nil && n > 0 && f[2] == method && match(f[3], path) {
				hit, f[1] = f[0], strconv.Itoa(n-1)
			}
			rules.WriteString(strings.Join(f, " ") + "\n")
		}
		_ = os.WriteFile(s.file("fail"), []byte(rules.String()), 0o644)
		switch hit {
		case "", "-":
		case "401":
			return errTokenInvalid
		case "429":
			return errRateLimit
		default:
			code, err := strconv.Atoi(hit)
			if err != nil || code < 100 || code > 999 {
				code = 500
			}
			return reply{code, errInternal.body}
		}
	}

	if s.count("429") {
		return errRateLimit
	}
	if s.count("refuse") {
		return reply{400, `{"err":"Bad request","ECODE":"INPUT_002"}`}
	}
	if auth != Token {
		return errTokenInvalid
	}

	rq.now = strconv.FormatInt(time.Now().Unix()*1000, 10)
	_ = os.MkdirAll(s.tasks(), 0o755)
	_ = os.MkdirAll(filepath.Join(s.dir, "comments"), 0o755)

	// The routes in the bash fake's case order, which decides between overlapping patterns.
	key := method + " " + path
	switch {
	case match("GET /task/*/comment", key):
		return s.getComments(rq)
	case match("POST /task/*/comment", key):
		return s.postComment(rq)
	case match("POST /task/*/checklist", key):
		return s.postChecklist(rq)
	case match("POST /checklist/*/checklist_item", key):
		return s.postChecklistItem(rq)
	case match("POST /task/*/tag/*", key), match("DELETE /task/*/tag/*", key):
		return s.tag(rq)
	case match("GET /task/*", key):
		return s.getTask(rq)
	case match("PUT /task/*", key):
		return s.putTask(rq)
	case match("POST /task/*/link/*", key):
		return s.link(rq)
	case match("DELETE /task/*", key):
		_ = os.Remove(s.task(strings.TrimPrefix(path, "/task/")))
		return reply{204, ""}
	case match("POST /list/*/task", key):
		return s.postTask(rq)
	case match("GET /list/*/task", key):
		return s.listTasks(rq)
	case match("GET /list/*", key):
		l := strings.TrimPrefix(path, "/list/")
		return s.wrap(s.stfile(l), "id", l, "statuses")
	case match("GET /space/*/tag", key):
		return s.wrap(s.file("space-tags.json"), "tags")
	case match("POST /space/*/tag", key):
		return s.postSpaceTag(rq)
	case match("GET /space/*", key):
		// The bash fake had no such route; ClickUp gives a space's statuses here.
		return s.wrap(s.file("statuses.json"), "id", strings.TrimPrefix(path, "/space/"), "statuses")
	case match("GET /team/*/task", key):
		return s.teamTasks(rq)
	}
	return errNoRoute
}

// jqEdit runs a jq filter over a task file in place, as `jq "$f" t.json > t.tmp && mv t.tmp t.json`.
func (s *Server) jqEdit(task, filter string) {
	tmp := strings.TrimSuffix(task, ".json") + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return
	}
	cmd := exec.Command("jq", filter, task)
	cmd.Stdout, cmd.Stderr = out, os.Stderr
	err = cmd.Run()
	out.Close()
	if err == nil {
		_ = os.Rename(tmp, task)
	}
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func (s *Server) tasks() string         { return filepath.Join(s.dir, "tasks") }
func (s *Server) task(id string) string { return s.tasks() + "/" + id + ".json" }
func (s *Server) comments(id string) string {
	return filepath.Join(s.dir, "comments") + "/" + id + ".json"
}

// stfile is the statuses file of a list: its own if it has one, the shared one otherwise.
func (s *Server) stfile(list string) string {
	if p := s.file("statuses-" + list + ".json"); isFile(p) {
		return p
	}
	return s.file("statuses.json")
}

// listof is the list id of a task, `.list.id // ""` printed raw.
func (s *Server) listof(id string) string {
	t, err := load(s.task(id))
	if l := field(field(t, "list"), "id"); err == nil && truthy(l) {
		return raw(l)
	}
	return ""
}

func load(p string) (any, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return parse(b)
}

// save writes a value as jq writes a file: indented, newline-terminated, through a temporary file
// so a reader never sees half of it.
func save(p, tmp string, v any) {
	if os.WriteFile(tmp, append(encode(v, true), '\n'), 0o644) == nil {
		_ = os.Rename(tmp, p)
	}
}

func (s *Server) saveTask(id string, v any) { save(s.task(id), s.tasks()+"/"+id+".tmp", v) }

// fileReply answers with a file as `reply 200 "$(cat f)"` does: trailing newlines dropped.
func fileReply(p string) reply {
	b, _ := os.ReadFile(p)
	return reply{200, strings.TrimRight(string(b), "\n")}
}

// wrap answers {k1: v1, ..., last: <file>}. A missing or broken file made jq fail in the bash fake,
// which then answered 200 with nothing; so does this.
func (s *Server) wrap(p string, kv ...string) reply {
	v, err := load(p)
	if err != nil {
		return reply{200, ""}
	}
	o := newObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.set(kv[i], kv[i+1])
	}
	o.set(kv[len(kv)-1], v)
	return reply{200, string(encode(o, false))}
}

// touch sets date_updated to now, a string, as `jq --arg n "$now" '.date_updated = $n'` does.
func (s *Server) touch(id, now string) {
	t, err := load(s.task(id))
	if o, ok := t.(*object); err == nil && ok {
		o.set("date_updated", now)
		s.saveTask(id, o)
	}
}

// allTasks reads every task file in glob order, as `cat tasks/*.json | jq -s` does. Any broken file
// made that jq fail, so it is an error here.
func (s *Server) allTasks() ([]any, error) {
	ps, _ := filepath.Glob(filepath.Join(s.tasks(), "*.json"))
	slices.Sort(ps)
	all := []any{}
	for _, p := range ps {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		vs, err := parseStream(b)
		if err != nil {
			return nil, err
		}
		all = append(all, vs...)
	}
	return all, nil
}

// plain is the text ClickUp makes of markdown: no heading marks, no bold.
func plain(md string) string {
	ls := strings.Split(md, "\n")
	for i, l := range ls {
		if h := strings.TrimLeft(l, "#"); len(h) < len(l) && strings.HasPrefix(h, " ") {
			l = h[1:]
		}
		ls[i] = strings.ReplaceAll(l, "**", "")
	}
	return strings.Join(ls, "\n")
}

// checklist answers {checklist: <the checklist cid of the task>}, or nothing when it is not there.
func checklist(t any, cid string) reply {
	for _, c := range array(field(t, "checklists")) {
		if equal(field(c, "id"), cid) {
			return reply{200, string(encode(obj("checklist", c), false))}
		}
	}
	return reply{200, ""}
}

func (s *Server) getComments(rq request) reply {
	id := strings.TrimSuffix(strings.TrimPrefix(rq.path, "/task/"), "/comment")
	if !isFile(s.task(id)) {
		return errMissing
	}
	v, err := load(s.comments(id))
	cs, ok := v.([]any)
	if err != nil || !ok {
		return reply{200, `{"comments":[]}`}
	}
	start := 0
	if sid := rq.q("start_id"); sid != "" {
		i := slices.IndexFunc(cs, func(c any) bool { return equal(field(c, "id"), sid) })
		if i < 0 {
			i = len(cs)
		}
		start = min(i+1, len(cs))
	}
	page := cs[start:min(start+25, len(cs))]
	return reply{200, string(encode(obj("comments", page), false))}
}

func (s *Server) postComment(rq request) reply {
	id := strings.TrimSuffix(strings.TrimPrefix(rq.path, "/task/"), "/comment")
	if !isFile(s.task(id)) {
		return errMissing
	}
	b, err := parse([]byte(rq.data))
	if n, ok := length(field(b, "comment_text")); err != nil || !ok || n > commentLimit {
		return reply{413, `{"err":"Comment content exceeds maximum allowed length of 40000 characters","ECODE":"COMM_160"}`}
	}
	cf := s.comments(id)
	if !isFile(cf) {
		_ = os.WriteFile(cf, []byte("[]\n"), 0o644)
	}
	if v, err := load(cf); err == nil {
		if cs, ok := v.([]any); ok {
			c := obj("id", "c"+rq.now+strconv.Itoa(len(cs)), "comment_text", field(b, "comment_text"),
				"date", rq.now, "user", obj("username", "tester"))
			save(cf, strings.TrimSuffix(cf, ".json")+".tmp", append([]any{c}, cs...))
		}
	}
	if s.count("lost") {
		return errInternal
	}
	return reply{200, `{"id":"c1"}`}
}

func (s *Server) postChecklist(rq request) reply {
	id := strings.TrimSuffix(strings.TrimPrefix(rq.path, "/task/"), "/checklist")
	if !isFile(s.task(id)) {
		return errMissing
	}
	t, _ := load(s.task(id))
	cls := array(field(t, "checklists"))
	cid := "cl" + id + strconv.Itoa(len(cls))
	if b, err := parse([]byte(rq.data)); err == nil {
		if o, ok := t.(*object); ok {
			o.set("checklists", append(slices.Clone(cls), obj("id", cid, "name", field(b, "name"), "items", []any{})))
			s.saveTask(id, o)
		}
	}
	s.touch(id, rq.now)
	t, _ = load(s.task(id))
	return checklist(t, cid)
}

func (s *Server) postChecklistItem(rq request) reply {
	cid := strings.TrimSuffix(strings.TrimPrefix(rq.path, "/checklist/"), "/checklist_item")
	// The bash fake found the task with `grep -lF '"<cid>"' tasks/*.json`: the first file whose text
	// holds the quoted id anywhere.
	ps, _ := filepath.Glob(filepath.Join(s.tasks(), "*.json"))
	slices.Sort(ps)
	f := ""
	for _, p := range ps {
		if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), `"`+cid+`"`) {
			f = p
			break
		}
	}
	if f == "" {
		return reply{404, `{"err":"Checklist not found","ECODE":"CHECK_004"}`}
	}
	id := strings.TrimSuffix(filepath.Base(f), ".json")
	b, berr := parse([]byte(rq.data))
	t, terr := load(f)
	if cls, ok := field(t, "checklists").([]any); ok && berr == nil && terr == nil {
		for _, c := range cls {
			if co, ok := c.(*object); ok && equal(field(co, "id"), cid) {
				items := array(field(co, "items"))
				item := obj("id", cid+"-"+strconv.Itoa(len(items)), "name", field(b, "name"))
				co.set("items", append(slices.Clone(items), item))
			}
		}
		save(f, f+".tmp", t)
	}
	s.touch(id, rq.now)
	if s.count("lost") {
		return errInternal
	}
	t, _ = load(f)
	return checklist(t, cid)
}

func (s *Server) tag(rq request) reply {
	rest := strings.TrimPrefix(rq.path, "/task/")
	id, _, _ := strings.Cut(rest, "/")
	tag := unescape(rq.path[strings.LastIndex(rq.path, "/tag/")+len("/tag/"):], false)
	if !isFile(s.task(id)) {
		return errMissing
	}
	t, err := load(s.task(id))
	if o, ok := t.(*object); err == nil && ok {
		tags := array(field(o, "tags"))
		if rq.method == "POST" {
			tags = uniqueBy(append(slices.Clone(tags), obj("name", tag)), func(v any) any { return field(v, "name") })
		} else {
			tags = slices.DeleteFunc(slices.Clone(tags), func(v any) bool { return equal(field(v, "name"), tag) })
		}
		o.set("tags", tags)
		s.saveTask(id, o)
	}
	s.touch(id, rq.now)
	return reply{200, "{}"}
}

func (s *Server) getTask(rq request) reply {
	id := strings.TrimPrefix(rq.path, "/task/")
	if !isFile(s.task(id)) {
		return errMissing
	}
	t, err := load(s.task(id))
	all, aerr := s.allTasks()
	o, ok := t.(*object)
	if err != nil || aerr != nil || !ok {
		return reply{200, ""}
	}
	subs := []any{}
	for _, x := range all {
		if equal(field(x, "parent"), field(o, "id")) {
			subs = append(subs, x)
		}
	}
	o.set("subtasks", subs)
	// The live API gives markdown_description only when asked for it.
	if rq.q("include_markdown_description") != "true" {
		o.del("markdown_description")
	}
	return reply{200, string(encode(o, false))}
}

// validStatus is the bash fake's check that a status the body names exists in the list.
func validStatus(stfile string, b any) bool {
	st, err := load(stfile)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(array(st), func(x any) bool { return equal(field(x, "status"), field(b, "status")) })
}

func statusNamed(st any, name any) any {
	for _, x := range array(st) {
		if equal(field(x, "status"), name) {
			return x
		}
	}
	return nil
}

func (s *Server) putTask(rq request) reply {
	id := strings.TrimPrefix(rq.path, "/task/")
	if !isFile(s.task(id)) {
		return errMissing
	}
	stf := s.stfile(s.listof(id))
	b, berr := parse([]byte(rq.data))
	if berr == nil && truthy(field(b, "status")) && !validStatus(stf, b) {
		return errNoStatus
	}
	// One jq program did every change, so anything it would have failed on leaves the task as it was.
	st, sterr := load(stf)
	t, terr := load(s.task(id))
	o, ok := t.(*object)
	bo, bok := b.(*object)
	md, hasMD := any(nil), false
	if bok {
		md, hasMD = bo.get("markdown_content")
	}
	mds, mdok := md.(string)
	if berr == nil && sterr == nil && terr == nil && ok && bok && (!hasMD || mdok) {
		if v := field(b, "status"); truthy(v) {
			if x := statusNamed(st, v); x != nil {
				o.set("status", x)
			}
		}
		if v := field(b, "parent"); truthy(v) {
			o.set("parent", v)
		}
		if v := field(b, "name"); truthy(v) {
			o.set("name", v)
		}
		if hasMD {
			o.set("markdown_description", mds)
			o.set("text_content", plain(mds))
		}
		s.saveTask(id, o)
	}
	s.touch(id, rq.now)
	return fileReply(s.task(id))
}

func (s *Server) link(rq request) reply {
	id, _, _ := strings.Cut(strings.TrimPrefix(rq.path, "/task/"), "/")
	other := rq.path[strings.LastIndex(rq.path, "/link/")+len("/link/"):]
	if !isFile(s.task(id)) || !isFile(s.task(other)) {
		return errMissing
	}
	// Both tasks get {task_id: <other>, link_id: <id>}, the direction the live API writes.
	for _, x := range []string{id, other} {
		t, err := load(s.task(x))
		if o, ok := t.(*object); err == nil && ok {
			lt := append(slices.Clone(array(field(o, "linked_tasks"))), obj("task_id", other, "link_id", id))
			o.set("linked_tasks", uniqueBy(lt, func(v any) any { return v }))
			s.saveTask(x, o)
		}
		s.touch(x, rq.now)
	}
	t, _ := load(s.task(id))
	return reply{200, string(encode(obj("task", t), false))}
}

func (s *Server) postTask(rq request) reply {
	// The number is spent before the body is checked, as in the bash fake.
	n := 100
	if b, err := os.ReadFile(s.file("seq")); err == nil {
		n, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	n++
	_ = os.WriteFile(s.file("seq"), []byte(strconv.Itoa(n)+"\n"), 0o644)
	id := "t" + strconv.Itoa(n)
	l := strings.TrimSuffix(strings.TrimPrefix(rq.path, "/list/"), "/task")
	stf := s.stfile(l)
	b, berr := parse([]byte(rq.data))
	if berr == nil && truthy(field(b, "status")) && !validStatus(stf, b) {
		return errNoStatus
	}
	// The bash fake redirected jq's output into the task file, so whatever jq failed on left an
	// empty file behind; newTask gives nil for those cases.
	var out []byte
	if t := newTask(b, berr, stf, id, l, rq.now); t != nil {
		out = append(encode(t, true), '\n')
	}
	_ = os.WriteFile(s.task(id), out, 0o644)
	if s.count("lost") {
		return errInternal
	}
	return fileReply(s.task(id))
}

func newTask(b any, berr error, stf, id, l, now string) *object {
	st, err := load(stf)
	if berr != nil || err != nil {
		return nil
	}
	want := field(b, "status")
	if !truthy(want) {
		if a := array(st); len(a) > 0 {
			want = field(a[0], "status")
		}
	}
	status := statusNamed(st, want)
	if status == nil {
		return nil
	}
	md := field(b, "markdown_content")
	text := ""
	if truthy(md) {
		s, ok := md.(string)
		if !ok {
			return nil
		}
		text = plain(s)
	}
	tags := []any{}
	switch tv := field(b, "tags").(type) {
	case nil, bool:
		if tv == true {
			return nil
		}
	case []any:
		for _, x := range tv {
			tags = append(tags, obj("name", x))
		}
	default:
		return nil
	}
	parent := field(b, "parent")
	if !truthy(parent) {
		parent = nil
	}
	t := obj("id", id, "name", field(b, "name"), "url", "https://app.clickup.com/t/"+id, "parent", parent,
		"list", obj("id", l), "status", status, "tags", tags, "text_content", text,
		"date_updated", now, "date_created", now)
	if truthy(md) {
		t.set("markdown_description", md)
	}
	return t
}

func (s *Server) listTasks(rq request) reply {
	l := strings.TrimSuffix(strings.TrimPrefix(rq.path, "/list/"), "/task")
	if p := rq.q("page"); p != "" && p != "0" {
		return emptyPage
	}
	closed := rq.q("include_closed") == "true"
	all, err := s.allTasks()
	if err != nil {
		return reply{200, ""}
	}
	tasks := []any{}
	for _, t := range all {
		if equal(field(field(t, "list"), "id"), l) && (closed || !equal(field(field(t, "status"), "type"), "closed")) {
			tasks = append(tasks, t)
		}
	}
	return reply{200, string(encode(obj("tasks", tasks, "last_page", true), false))}
}

func (s *Server) postSpaceTag(rq request) reply {
	p := s.file("space-tags.json")
	v, err := load(p)
	b, berr := parse([]byte(rq.data))
	if err == nil && berr == nil && (v == nil || isArray(v)) {
		save(p, s.file("st.tmp"), append(slices.Clone(array(v)), field(b, "tag")))
	}
	return reply{200, "{}"}
}

func isArray(v any) bool { _, ok := v.([]any); return ok }

func (s *Server) teamTasks(rq request) reply {
	if p := rq.q("page"); p != "" && p != "0" {
		return emptyPage
	}
	// The bash fake read only the escaped key; a literal tags[] is taken too.
	tag := rq.q("tags%5B%5D")
	if tag == "" {
		tag = rq.q("tags[]")
	}
	tag = unescape(tag, true)
	closed := rq.q("include_closed") == "true"
	since := rq.q("date_updated_gt")
	if since == "" {
		since = "0"
	}
	all, err := s.allTasks()
	if err != nil {
		return reply{200, ""}
	}
	tasks := []any{}
	for _, t := range all {
		// jq's `and` stops at the first false operand, so a task already filtered out never has its
		// date read; a date that does not parse made that jq fail, and the answer was empty.
		if tag != "" && !hasTag(field(t, "tags"), tag) {
			continue
		}
		if !closed && equal(field(field(t, "status"), "type"), "closed") {
			continue
		}
		du, ok1 := tonumber(field(t, "date_updated"))
		sn, ok2 := tonumber(since)
		if !ok1 || !ok2 {
			return reply{200, ""}
		}
		if du > sn {
			tasks = append(tasks, t)
		}
	}
	return reply{200, string(encode(obj("tasks", tasks, "last_page", true), false))}
}

// hasTag is `any(.tags[]?; .name == $t)`.
func hasTag(tags any, tag string) bool {
	var vs []any
	switch tv := tags.(type) {
	case []any:
		vs = tv
	case *object:
		for _, k := range tv.keys {
			vs = append(vs, tv.vals[k])
		}
	}
	return slices.ContainsFunc(vs, func(v any) bool { return equal(field(v, "name"), tag) })
}
