package clickup

// A decision a coordinator waits on from the owner is a task on its own list (decision_list in the
// config): its name the question, its description the context and the options, one front tag, a
// link to the task it is about. The list's first open status means waiting, its first closed one
// answered, unless decision_status_waiting / decision_status_answered name others;
// decision_status_info names the status the owner sets to have a decision described better. The
// list stays out of the cache, so decisions never show up in 'ct find', duplicates or collisions.
//
// A decision's number is hc-hive's, never a person's: 'D-<n> ' in front of the question, one counter
// for the whole list (every front, open and closed) and clickup/decision.last, the highest number
// this machine gave, so the number of a deleted or archived decision does not come back either. A
// number goes to decision.last before the POST or PUT that gives it: a write that fails leaves a
// gap, never a number given twice. The read of the highest number, decision.last and the POST hold
// clickup/decision.lock, the same flock the bash version takes: two fronts on this machine never
// draw the same number (a coordinator on another machine is not covered).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/jmcjm/Hivemind/internal/lock"
)

func init() { ctCommands["decision"] = ctDecision }

const decisionUsage = `usage: hc-hive ct decision new --name "<the question>" [--task ID] [--desc FILE] [--front F] | answer <D-n|id> --comment TEXT|@FILE | info <D-n|id> [--add TEXT|@FILE] [--desc FILE] | list [--front F|--all] [--open|--info] | number [--yes]`

// decisionInfoHeading opens the section 'decision info' appends; a section under it, at any date,
// is how a second run recognises an addition made already.
const decisionInfoHeading = "Coordinator's addition"

func ctDecision(e *ctEnv, args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "new":
		return decisionNew(e, args)
	case "answer":
		return decisionAnswer(e, args)
	case "info":
		return decisionInfoCmd(e, args)
	case "list":
		return decisionList(e, args)
	case "number":
		return decisionNumber(e, args)
	}
	return e.die("%s", decisionUsage)
}

// --- helpers --------------------------------------------------------------------------------------

// decisionValue is the value after the flag at args[i]; a missing or empty one ends the command,
// as bash's ${2:?…} did.
func decisionValue(e *ctEnv, args []string, i int, need string) (string, error) {
	if i+1 >= len(args) || args[i+1] == "" {
		return "", e.die("%s needs %s", args[i], need)
	}
	return args[i+1], nil
}

// decisionTrim trims white space as cu_trim did.
func decisionTrim(s string) string { return strings.TrimFunc(s, isSpace) }

// decisionASCIILower is jq's ascii_downcase: only A-Z change.
func decisionASCIILower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

// decisionReadText reads a file as $(cat -- file) did: trailing newlines dropped, "-" is stdin.
func decisionReadText(path string) (string, error) {
	var b []byte
	var err error
	if path == "-" {
		b, err = io.ReadAll(os.Stdin)
	} else {
		b, err = os.ReadFile(path)
	}
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(b), "\n"), nil
}

// decisionReadable is test -r.
func decisionReadable(path string) bool { return syscall.Access(path, 4) == nil }

// decisionAt reads TEXT or @FILE.
func decisionAt(e *ctEnv, v string) (string, error) {
	if f, ok := strings.CutPrefix(v, "@"); ok {
		t, err := decisionReadText(f)
		if err != nil {
			return "", e.die("cannot read %s", f)
		}
		v = t
	}
	return decisionTrim(v), nil
}

// decisionNeed checks the decision list is configured and ClickUp reachable.
func decisionNeed(e *ctEnv) error {
	if e.cfg.Get("decision_list") == "" {
		return e.die("no decision list — set 'decision_list' in %s", e.cfg.Path)
	}
	return e.need()
}

// decisionLock takes clickup/decision.lock, waiting up to a minute for another numbering.
func decisionLock(e *ctEnv) (func(), error) {
	if err := os.MkdirAll(e.cfg.Dir, 0o777); err != nil {
		return nil, e.die("another decision is being numbered, try again")
	}
	unlock, err := lock.Flock(filepath.Join(e.cfg.Dir, "decision.lock"), 60*time.Second)
	if err != nil {
		return nil, e.die("another decision is being numbered, try again")
	}
	return unlock, nil
}

// decisionStatuses are the decision list's waiting, info and answered status. Each one is
// decision_status_<role> from the config when set, else waiting is the list's first open status,
// answered its first closed one, and info none (""): no decision asks for more then. A configured
// status the list does not have, or one status in two roles, is an error (said on stderr).
func decisionStatuses(e *ctEnv) ([3]string, error) {
	var st [3]string
	dl := e.cfg.Get("decision_list")
	b, err := e.c.Call("GET", "/list/"+dl, nil)
	if err != nil {
		e.say("%v", err)
		return st, exitError{1}
	}
	var v struct {
		Statuses []struct {
			Status string `json:"status"`
			Type   string `json:"type"`
		} `json:"statuses"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		e.say("GET /list/%s: unreadable answer: %v", dl, err)
		return st, exitError{1}
	}
	var names []string
	for _, s := range v.Statuses {
		names = append(names, decisionASCIILower(s.Status))
	}
	var cfg [3]string
	for i, k := range []string{"decision_status_waiting", "decision_status_info", "decision_status_answered"} {
		cfg[i] = strings.TrimFunc(decisionASCIILower(e.cfg.Get(k)), unicode.IsSpace)
	}
	var bad []string
	for _, c := range cfg {
		if c != "" && !contains(names, c) {
			bad = append(bad, c)
		}
	}
	if len(bad) > 0 {
		e.say("decision_status_* names a status the decision list %s does not have: %s — its statuses: %s",
			dl, strings.Join(bad, ", "), strings.Join(names, ", "))
		return st, exitError{1}
	}
	first := func(typ string) string {
		for i, s := range v.Statuses {
			if s.Type == typ {
				return names[i]
			}
		}
		return ""
	}
	st = cfg
	if st[0] == "" {
		st[0] = first("open")
	}
	if st[2] == "" {
		st[2] = first("closed")
	}
	if st[0] == "" || st[2] == "" {
		e.say("the decision list %s needs an open and a closed status", dl)
		return st, exitError{1}
	}
	var set []string
	for _, s := range st {
		if s != "" {
			set = append(set, s)
		}
	}
	uniq := slices.Clone(set)
	slices.Sort(uniq)
	if len(slices.Compact(uniq)) < len(set) {
		e.say("the decision statuses waiting, info and answered must differ (%s)", strings.Join(set, ", "))
		return st, exitError{1}
	}
	return st, nil
}

// decisionRole is waiting, info, answered or the status itself.
func decisionRole(status string, st [3]string) string {
	s := strings.ToLower(status)
	switch {
	case s == st[0]:
		return "waiting"
	case s == st[2]:
		return "answered"
	case st[1] != "" && s == st[1]:
		return "info"
	}
	return s
}

// decisions are every decision of the list, closed ones included, oldest first. A guard passes
// c.Once(): its reads are one attempt each.
func decisions(c *Client) ([]*Task, error) {
	dl := c.Cfg.Get("decision_list")
	var all []*Task
	for page := 0; page < 50; page++ {
		path := "/list/" + dl + "/task?include_closed=true&subtasks=true&page=" + strconv.Itoa(page)
		b, err := c.Call("GET", path, nil)
		if err != nil {
			return nil, err
		}
		var p struct {
			Tasks    []*Task `json:"tasks"`
			LastPage any     `json:"last_page"`
		}
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, &APIError{Unavailable, "GET " + path + ": unreadable answer: " + err.Error()}
		}
		all = append(all, p.Tasks...)
		if len(p.Tasks) < 100 || p.LastPage == true {
			break
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		return decisionCreated(all[i]) < decisionCreated(all[j])
	})
	return all, nil
}

func decisionCreated(t *Task) float64 {
	f, err := strconv.ParseFloat(string(t.DateCreated), 64)
	if err != nil {
		return 0
	}
	return f
}

// decisionMatch is the id of a waiting decision of front with that question, whatever its number.
// Case is compared as jq's ascii_downcase compared it: only A-Z fold, so the bash and the Go
// version agree on what a duplicate is.
func decisionMatch(cfg *Config, list []*Task, question, front string) (string, bool) {
	q := decisionASCIILower(question)
	for _, t := range list {
		if !t.Closed(cfg) && decisionASCIILower(Dquestion(t.Name)) == q && t.HasTag(front) && t.ID != "" {
			return t.ID, true
		}
	}
	return "", false
}

// decisionLast is the highest number this machine gave, 0 without one (or with a file that holds
// no number).
func decisionLast(cfg *Config) int {
	b, err := os.ReadFile(filepath.Join(cfg.Dir, "decision.last"))
	if err != nil {
		return 0
	}
	s := strings.TrimRight(string(b), "\n")
	if s == "" || strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

// decisionMark writes n to decision.last, through a .tmp file so a reader never sees half of it.
func decisionMark(cfg *Config, n int) error {
	path := filepath.Join(cfg.Dir, "decision.last")
	if err := os.WriteFile(path+".tmp", []byte(strconv.Itoa(n)+"\n"), 0o666); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// decisionHighest is the highest number on the list or in decision.last.
func decisionHighest(cfg *Config, list []*Task) int {
	m := 0
	for _, t := range list {
		if n, ok := Dnum(t.Name); ok && n > m {
			m = n
		}
	}
	return max(m, decisionLast(cfg))
}

var decisionRefRE = regexp.MustCompile(`^[Dd]-([1-9][0-9]*)$`)

// decisionID is the id of the decision with that number (an id is returned as it is); a number on
// no decision or on two is refused, before anything is written.
func decisionID(e *ctEnv, ref string) (string, error) {
	m := decisionRefRE.FindStringSubmatch(ref)
	if m == nil {
		return ref, nil
	}
	list, err := decisions(e.c)
	if err != nil {
		e.say("%v", err)
		e.say("cannot read the decision list")
		return "", exitError{1}
	}
	k, _ := strconv.Atoi(m[1])
	var ids []string
	for _, t := range list {
		if n, ok := Dnum(t.Name); ok && n == k && t.ID != "" {
			ids = append(ids, t.ID)
		}
	}
	up := strings.ToUpper(ref)
	switch len(ids) {
	case 0:
		e.say("no decision %s on the list", up)
		return "", exitError{1}
	case 1:
		return ids[0], nil
	}
	e.say("%s is on more than one decision (%s) — renumber all but one by hand", up, strings.Join(ids, ","))
	return "", exitError{1}
}

// --- new ------------------------------------------------------------------------------------------

var decisionOwnNumberRE = regexp.MustCompile(`^(\[[^\]]*\]|[Dd]-[0-9]+(?:[^0-9]|$))`)

// decision new --name Q [--task ID] [--desc FILE] [--front F]
func decisionNew(e *ctEnv, args []string) error {
	var name, task, desc, front string
	for i := 0; i < len(args); i++ {
		var v string
		var err error
		switch args[i] {
		case "--name":
			if v, err = decisionValue(e, args, i, "a question"); err != nil {
				return err
			}
			name = decisionTrim(v)
		case "--task":
			if task, err = decisionValue(e, args, i, "a task id"); err != nil {
				return err
			}
		case "--desc":
			if desc, err = decisionValue(e, args, i, "a file"); err != nil {
				return err
			}
		case "--front":
			if v, err = decisionValue(e, args, i, "a value"); err != nil {
				return err
			}
			if front, err = e.cfg.FrontTag(v); err != nil {
				return e.die("%v", err)
			}
		default:
			return e.die("ct decision new: unknown argument '%s'", args[i])
		}
		i++
	}
	if name == "" {
		return e.die(`usage: hc-hive ct decision new --name "<the question>" [--task ID] [--desc FILE] [--front F]`)
	}
	if strings.Contains(name, "\n") {
		return e.die("the name is the question in one line; the rest goes to --desc")
	}
	if m := decisionOwnNumberRE.FindStringSubmatch(name); m != nil {
		return e.die("'%s' in front of the question: the number is hc-hive's (D-<n>), give only the question", m[1])
	}
	if desc != "" && !decisionReadable(desc) {
		return e.die("cannot read %s", desc)
	}
	if front == "" {
		var err error
		if front, err = e.frontTag(); err != nil {
			return err
		}
	}
	if err := decisionNeed(e); err != nil {
		return err
	}
	st, err := decisionStatuses(e)
	if err != nil {
		return err
	}
	waiting := st[0]
	tname := ""
	if task != "" {
		t, _, err := e.c.GetTask(task)
		if err != nil {
			e.say("%v", err)
			return e.die("no task %s", task)
		}
		tname = t.Name
	}
	if err := e.c.EnsureTag(front); err != nil {
		e.say("%v", err)
		return e.die("cannot create the tag '%s' in the space", front)
	}
	unlock, err := decisionLock(e)
	if err != nil {
		return err
	}
	locked := true
	release := func() {
		if locked {
			unlock()
			locked = false
		}
	}
	defer release()
	list, err := decisions(e.c)
	if err != nil {
		e.say("%v", err)
		return e.die("cannot read the decision list — not creating")
	}
	if id, ok := decisionMatch(e.cfg, list, name, front); ok {
		return e.die("decision %s already waits with this question — hc-hive ct show %s", id, id)
	}
	n := decisionHighest(e.cfg, list) + 1
	if err := decisionMark(e.cfg, n); err != nil {
		return e.die("D-%d not written to %s — not creating", n, filepath.Join(e.cfg.Dir, "decision.last"))
	}
	md := ""
	if desc != "" {
		b, err := os.ReadFile(desc)
		if err != nil {
			return e.die("cannot read %s", desc)
		}
		// jq --rawfile replaced bytes that are no UTF-8; json/v2 would refuse them.
		md = strings.ToValidUTF8(string(b), "\uFFFD")
	}
	body := struct {
		Name            string   `json:"name"`
		Tags            []string `json:"tags"`
		Status          string   `json:"status"`
		MarkdownContent string   `json:"markdown_content,omitempty"`
	}{fmt.Sprintf("D-%d %s", n, name), []string{front}, waiting, md}
	// A POST that timed out may have landed: before a retry the guard looks for the decision.
	waitingNow := func(c *Client) (string, bool) {
		l, err := decisions(c)
		if err != nil {
			return "", false
		}
		return decisionMatch(e.cfg, l, name, front)
	}
	dl := e.cfg.Get("decision_list")
	out, err := e.c.Guarded("POST", "/list/"+dl+"/task", body, func() bool {
		_, ok := waitingNow(e.c.Once())
		return ok
	})
	if err != nil {
		e.say("%v", err)
		return e.die("decision not created")
	}
	var id string
	if len(out) == 0 {
		var ok bool
		if id, ok = waitingNow(e.c); !ok {
			return e.die("decision created, but not found afterwards")
		}
	} else {
		var v struct {
			ID Str `json:"id"`
		}
		json.Unmarshal(out, &v)
		id = string(v.ID)
	}
	release()
	fmt.Fprintf(e.out, "decision: D-%d %s https://app.clickup.com/t/%s\n", n, id, id)
	if task == "" {
		return nil
	}
	if _, err := e.c.Call("POST", "/task/"+id+"/link/"+task, nil); err != nil {
		e.say("%v", err)
		return e.die("decision D-%d not linked to %s — link it by hand", n, task)
	}
	if err := e.c.CommentOnce(task, fmt.Sprintf("🤖 decision waiting: D-%d %s (%s)", n, name, id), ""); err != nil {
		e.say("%v", err)
		return e.die("the note on %s not added", task)
	}
	fmt.Fprintf(e.out, "decision: D-%d linked to %s (%s)\n", n, task, tname)
	return nil
}

// --- answer ---------------------------------------------------------------------------------------

// decision answer <D-n|id> --comment TEXT|@FILE
func decisionAnswer(e *ctEnv, args []string) error {
	var id, comment string
	for i := 0; i < len(args); i++ {
		if args[i] == "--comment" {
			v, err := decisionValue(e, args, i, "a text")
			if err != nil {
				return err
			}
			comment = v
			i++
			continue
		}
		if id != "" {
			return e.die("ct decision answer: unexpected argument '%s'", args[i])
		}
		id = args[i]
	}
	comment, err := decisionAt(e, comment)
	if err != nil {
		return err
	}
	if id == "" || comment == "" {
		return e.die(`usage: hc-hive ct decision answer <D-n|id> --comment "<the answer>"|@FILE`)
	}
	if err := decisionNeed(e); err != nil {
		return err
	}
	if id, err = decisionID(e, id); err != nil {
		return err
	}
	t, _, err := e.c.GetTask(id)
	if err != nil {
		e.say("%v", err)
		return exitError{1}
	}
	if string(t.List.ID) != e.cfg.Get("decision_list") {
		return e.die("%s is not on the decision list", id)
	}
	st, err := decisionStatuses(e)
	if err != nil {
		return err
	}
	answered := st[2]
	if err := e.c.CommentOnce(id, "🤖 answer: "+comment, ""); err != nil {
		e.say("%v", err)
		return e.die("answer not added to %s", id)
	}
	if err := e.c.SetStatus(t, answered); err != nil {
		e.say("%v", err)
		return e.die("status of %s not set", id)
	}
	fmt.Fprintf(e.out, "decision: %s %s\n", id, answered)
	var linked []string
	for _, l := range t.LinkedTasks {
		for _, x := range []string{string(l.TaskID), string(l.LinkID)} {
			if x != "" && x != id && !contains(linked, x) {
				linked = append(linked, x)
			}
		}
	}
	for _, task := range linked {
		if err := e.c.CommentOnce(task, fmt.Sprintf("🤖 decision %s answered: %s — %s", id, t.Name, comment), ""); err != nil {
			e.say("%v", err)
			e.say("the answer not noted on %s", task)
			continue
		}
		fmt.Fprintf(e.out, "decision: answer noted on %s\n", task)
	}
	return nil
}

// --- info -----------------------------------------------------------------------------------------

// decisionInfoMarker is a digest of what was given, the same whatever day the run is: the bytes of
// the --desc file, a NUL, the addition.
func decisionInfoMarker(descBytes []byte, add string) string {
	h := sha256.New()
	h.Write(descBytes)
	h.Write([]byte{0})
	h.Write([]byte(add))
	return "hive-info:" + hex.EncodeToString(h.Sum(nil))[:12]
}

var decisionSectionRE = regexp.MustCompile(`(?:^|\n)## ` + regexp.QuoteMeta(decisionInfoHeading) + ` \([0-9-]+\)[ \t]*\n`)

// decisionPresent reports whether md has a section under hc-hive's heading (any date) that holds just
// add: after the heading only white space, add, then only white space up to the end of md or a
// heading of level one or two. md is the description as the bash version fed it to jq, with the
// newline of its here-string after it.
func decisionPresent(md, add string) bool {
	for _, loc := range decisionSectionRE.FindAllStringIndex(md, -1) {
		rest := strings.TrimLeftFunc(md[loc[1]:], unicode.IsSpace)
		after, ok := strings.CutPrefix(rest, add)
		if !ok {
			continue
		}
		ws := len(after) - len(strings.TrimLeftFunc(after, unicode.IsSpace))
		if ws == len(after) {
			return true
		}
		if ws > 0 && after[ws-1] == '\n' && (strings.HasPrefix(after[ws:], "# ") || strings.HasPrefix(after[ws:], "## ")) {
			return true
		}
	}
	return false
}

// decisionToday is the date of the info heading: HIVE_TEST_TODAY (YYYY-MM-DD) when set, so the
// tests can make "another day" without a date shim the Go binary would not see; else today, local.
func decisionToday(e *ctEnv) string {
	if e.p != nil && e.p.Getenv != nil {
		if d := e.p.Getenv("HIVE_TEST_TODAY"); d != "" {
			return d
		}
	}
	return time.Now().Format("2006-01-02")
}

// decision info <D-n|id> [--add TEXT|@FILE] [--desc FILE] — the coordinator's addition to a decision
// the owner set to info. The owner reads a decision in its description, so the addition goes there
// as a section of its own (never to a comment, which is narrow and shows no markdown); the decision
// gets one line of a comment with a marker of the input, and goes back to waiting. A second run with
// the same input changes nothing.
func decisionInfoCmd(e *ctEnv, args []string) error {
	var id, add, desc string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--add", "--comment":
			v, err := decisionValue(e, args, i, "a text")
			if err != nil {
				return err
			}
			add = v
			i++
		case "--desc":
			v, err := decisionValue(e, args, i, "a file")
			if err != nil {
				return err
			}
			desc = v
			i++
		default:
			if id != "" {
				return e.die("ct decision info: unexpected argument '%s'", args[i])
			}
			id = args[i]
		}
	}
	add, err := decisionAt(e, add)
	if err != nil {
		return err
	}
	if id == "" || add == "" && desc == "" {
		return e.die(`usage: hc-hive ct decision info <D-n|id> --add "<what is added>"|@FILE [--desc FILE]`)
	}
	if desc != "" && !decisionReadable(desc) {
		return e.die("cannot read %s", desc)
	}
	if err := decisionNeed(e); err != nil {
		return err
	}
	st, err := decisionStatuses(e)
	if err != nil {
		return err
	}
	waiting, info := st[0], st[1]
	if info == "" {
		return e.die("the decision list has no info status — set 'decision_status_info' in %s", e.cfg.Path)
	}
	if id, err = decisionID(e, id); err != nil {
		return err
	}
	b, err := e.c.Call("GET", "/task/"+id+"?include_markdown_description=true", nil)
	if err != nil {
		e.say("%v", err)
		return exitError{1}
	}
	t, err := ParseTask(b)
	if err != nil {
		e.say("GET /task/%s: unreadable answer: %v", id, err)
		return exitError{1}
	}
	if string(t.List.ID) != e.cfg.Get("decision_list") {
		return e.die("%s is not on the decision list", id)
	}
	var descBytes []byte
	if desc != "" {
		if descBytes, err = os.ReadFile(desc); err != nil {
			return e.die("cannot read %s", desc)
		}
	}
	mark := decisionInfoMarker(descBytes, add)
	switch role := decisionRole(t.Status.Status, st); role {
	case "info":
	case "waiting":
		ok, err := e.c.HasComment(id, mark, true)
		if ok {
			fmt.Fprintf(e.out, "decision: %s waits already with this addition — nothing to do\n", id)
			return nil
		}
		if err != nil {
			return e.die("cannot read the comments of %s", id)
		}
		return e.die("%s waits ('%s'): the owner asked for nothing more. 'info' is for a decision in '%s' — hc-hive ct decision list --info", id, waiting, info)
	case "answered":
		return e.die("%s is answered already — hc-hive ct show %s", id, id)
	default:
		return e.die("%s is in '%s', not in '%s' — hc-hive ct show %s", id, role, info, id)
	}
	var md string
	switch {
	case desc != "":
		md = strings.TrimRight(string(descBytes), "\n")
	case t.MarkdownDescription != nil:
		md = strings.TrimRight(*t.MarkdownDescription, "\n")
	default:
		plain := ""
		if t.TextContent != nil {
			plain += *t.TextContent
		}
		if t.Description != nil {
			plain += *t.Description
		}
		if strings.TrimFunc(plain, unicode.IsSpace) != "" {
			return e.die("ClickUp gave the description of %s without its markdown — not rewriting it; add to it by hand", id)
		}
	}
	heading := decisionInfoHeading + " (" + decisionToday(e) + ")"
	updated := md
	if add != "" && !decisionPresent(md+"\n", add) {
		updated = decisionTrim(md)
		if updated != "" {
			updated += "\n\n"
		}
		updated += "## " + heading + "\n\n" + add
	}
	if desc != "" || updated != md {
		body := struct {
			MarkdownContent string `json:"markdown_content"`
		}{strings.ToValidUTF8(updated, "\uFFFD")}
		if _, err := e.c.Call("PUT", "/task/"+id, body); err != nil {
			e.say("%v", err)
			return e.die("the description of %s not updated", id)
		}
		fmt.Fprintf(e.out, "decision: %s description updated\n", id)
	} else {
		fmt.Fprintf(e.out, "decision: %s has this addition in its description already\n", id)
	}
	text := "🤖 description updated: rewritten"
	if add != "" {
		text = "🤖 description updated: " + heading
	}
	if err := e.c.CommentOnce(id, text+" · "+mark, mark); err != nil {
		e.say("%v", err)
		return e.die("the note on %s not added", id)
	}
	if err := e.c.SetStatus(t, waiting); err != nil {
		e.say("%v", err)
		return e.die("status of %s not set back to '%s'", id, waiting)
	}
	fmt.Fprintf(e.out, "decision: %s %s\n", id, waiting)
	return nil
}

// --- list -----------------------------------------------------------------------------------------

// decisionTSV escapes a field as jq's @tsv does; the table shows what bash showed.
var decisionTSV = strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)

// decision list [--front F|--all] [--open|--info]
func decisionList(e *ctEnv, args []string) error {
	var front string
	var open, infoOnly bool
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--front":
			v, err := decisionValue(e, args, i, "a value")
			if err != nil {
				return err
			}
			if front, err = e.cfg.FrontTag(v); err != nil {
				return e.die("%v", err)
			}
			i++
		case "--all":
			front = "all"
		case "--open":
			open = true
		case "--info":
			infoOnly = true
		default:
			return e.die("ct decision list: unknown argument '%s'", args[i])
		}
	}
	if front == "" {
		var err error
		if front, err = e.frontTag(); err != nil {
			return err
		}
	}
	if err := decisionNeed(e); err != nil {
		return err
	}
	st, err := decisionStatuses(e)
	if err != nil {
		return err
	}
	if infoOnly && st[1] == "" {
		return e.die("the decision list has no info status — set 'decision_status_info' in %s", e.cfg.Path)
	}
	list, err := decisions(e.c)
	if err != nil {
		e.say("%v", err)
		return exitError{1}
	}
	now := float64(time.Now().Unix())
	var rows [][7]string
	for _, t := range list {
		s := decisionASCIILower(t.Status.Status)
		role := s
		switch {
		case s == st[0]:
			role = "waiting"
		case st[1] != "" && s == st[1]:
			role = "info"
		case s == st[2]:
			role = "answered"
		}
		if front != "all" && !t.HasTag(front) || open && t.Closed(e.cfg) || infoOnly && role != "info" {
			continue
		}
		h := math.Floor((now - decisionCreated(t)/1000) / 3600)
		age := strconv.FormatFloat(h, 'f', -1, 64) + "h"
		if h >= 48 {
			age = strconv.FormatFloat(math.Floor(h/24), 'f', -1, 64) + "d"
		}
		num := "-"
		if n, ok := Dnum(t.Name); ok {
			num = "D-" + strconv.Itoa(n)
		}
		var linked []string
		for _, l := range t.LinkedTasks {
			for _, x := range []string{string(l.TaskID), string(l.LinkID)} {
				if x != "" && x != t.ID {
					linked = append(linked, x)
				}
			}
		}
		slices.Sort(linked)
		linked = slices.Compact(linked)
		row := [7]string{num, t.ID, role, dash(strings.Join(t.Short(e.cfg, "front"), ",")), age,
			dash(strings.Join(linked, ",")), oneLine(Dquestion(t.Name))}
		for i := range row {
			row[i] = decisionTSV.Replace(row[i])
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		fmt.Fprintln(e.out, "no decisions")
		return nil
	}
	const format = "%-6s %-11s %-14s %-10s %-5s %-11s %s\n"
	fmt.Fprintf(e.out, format, "number", "id", "status", "front", "age", "task", "question")
	for _, r := range rows {
		fmt.Fprintf(e.out, format, r[0], r[1], r[2], r[3], r[4], r[5], r[6])
	}
	return nil
}

// --- number ---------------------------------------------------------------------------------------

var decisionBracketRE = regexp.MustCompile(`^\[[^\]]*\]`)

// decision number [--yes] — numbers the decisions without a number, oldest first, after the highest
// number on the list or in decision.last, and drops a hand-made '[...] ' from the front of the name.
// A dry run unless --yes; a decision renamed in ClickUp since it was read is skipped, a rename
// ClickUp refuses fails the run and leaves its number unused. A second run changes nothing.
func decisionNumber(e *ctEnv, args []string) error {
	yes := false
	if len(args) > 0 {
		// Only the first argument counts, as in the bash version.
		switch args[0] {
		case "--yes":
			yes = true
		case "":
		default:
			return e.die("usage: hc-hive ct decision number [--yes]")
		}
	}
	if err := decisionNeed(e); err != nil {
		return err
	}
	unlock, err := decisionLock(e)
	if err != nil {
		return err
	}
	defer unlock()
	list, err := decisions(e.c)
	if err != nil {
		e.say("%v", err)
		return e.die("cannot read the decision list")
	}
	m := decisionHighest(e.cfg, list)
	type plan struct {
		id, old, new string
		n            int
	}
	var plans []plan
	for _, t := range list {
		if _, ok := Dnum(t.Name); ok {
			continue
		}
		n := m + len(plans) + 1
		q := t.Name
		if loc := decisionBracketRE.FindStringIndex(q); loc != nil {
			q = strings.TrimLeftFunc(q[loc[1]:], unicode.IsSpace)
		}
		if q == "" {
			q = t.Name
		}
		plans = append(plans, plan{t.ID, t.Name, fmt.Sprintf("D-%d %s", n, q), n})
	}
	nPlan, nSkip, nFail := 0, 0, 0
	for _, p := range plans {
		if yes {
			t, _, err := e.c.GetTask(p.id)
			if err != nil || t.Name != p.old {
				fmt.Fprintf(e.out, "%-5s %-11s %s (renamed or gone since it was read)\n", "SKIP", p.id, p.old)
				nSkip++
				continue
			}
			if err := decisionMark(e.cfg, p.n); err != nil {
				return e.die("D-%d not written to %s — stopping", p.n, filepath.Join(e.cfg.Dir, "decision.last"))
			}
			body := struct {
				Name string `json:"name"`
			}{p.new}
			if _, err := e.c.Call("PUT", "/task/"+p.id, body); err != nil {
				e.say("%v", err)
				fmt.Fprintf(e.out, "%-5s %-11s %s (not renamed)\n", "FAIL", p.id, p.old)
				nFail++
				continue
			}
		}
		verb := "PLAN"
		if yes {
			verb = "DONE"
		}
		fmt.Fprintf(e.out, "%-5s %-11s %s -> %s\n", verb, p.id, p.old, p.new)
		nPlan++
	}
	dry := ""
	if !yes {
		dry = " — dry run, rerun with --yes to write"
	}
	fmt.Fprintf(e.out, "number: %d to number, %d skipped, %d failed%s\n", nPlan, nSkip, nFail, dry)
	if nFail > 0 {
		return exitError{1}
	}
	return nil
}
