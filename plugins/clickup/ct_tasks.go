package clickup

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// The task subcommands of 'hc-hive ct', ported from skill/clickup.sh (ct_find … ct_ack). Output,
// exit codes, the order of writes and the API calls follow the bash version: the test suite
// counts requests and reads their bodies.

func init() {
	ctCommands["find"] = ctFind
	ctCommands["new"] = ctNew
	ctCommands["show"] = ctShow
	ctCommands["set"] = ctSet
	ctCommands["check"] = ctCheck
	ctCommands["apply"] = ctApply
	ctCommands["stale"] = ctStale
	ctCommands["todo"] = ctTodo
	ctCommands["sync"] = ctSync
	ctCommands["ack"] = ctAck
}

// cttVal is the value after option args[i], as bash's ${2:?msg} takes it: a missing or empty one
// ends the command with msg. With empty true it is ${2?msg}: only a missing one does.
func cttVal(e *ctEnv, args []string, i int, msg string, empty bool) (string, error) {
	if i+1 >= len(args) || !empty && args[i+1] == "" {
		return "", e.die("%s", msg)
	}
	return args[i+1], nil
}

// cttFail prints an error the way bash's cu_api (or the helper that failed) printed it, then ends
// the command with "clickup: <msg>".
func (e *ctEnv) cttFail(err error, format string, a ...any) error {
	if err != nil {
		e.say("%v", err)
	}
	return e.die(format, a...)
}

// cttTrim is bash's cu_trim: leading and trailing white space off.
func cttTrim(s string) string { return strings.TrimFunc(s, isSpace) }

// cttReadFile is `$(cat -- file)`: the file with its trailing newlines cut.
func cttReadFile(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return strings.TrimRight(string(b), "\n"), true
}

// cttState is the swarm as hc-hive state gives it; nil where hc-hive is not around.
func (e *ctEnv) cttState() *hiveplugin.Swarm {
	if e.p == nil || e.p.State == nil {
		return nil
	}
	sw, err := e.p.State(e.ctx)
	if err != nil {
		return nil
	}
	return sw
}

// --- find ---------------------------------------------------------------------------------------

func ctFind(e *ctEnv, args []string) error {
	var mods, area, front string
	closed := false
	var words []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--module":
			v, err := cttVal(e, args, i, "--module needs a value", false)
			if err != nil {
				return err
			}
			if mods, err = e.cfg.Modules(v); err != nil {
				return e.die("%v", err)
			}
			i++
		case "--area":
			v, err := cttVal(e, args, i, "--area needs a value", false)
			if err != nil {
				return err
			}
			t, err := e.cfg.Tag("area", v)
			if err != nil {
				return e.die("%v", err)
			}
			area = e.cfg.Short("area", t)
			i++
		case "--front":
			v, err := cttVal(e, args, i, "--front needs a value", false)
			if err != nil {
				return err
			}
			t, err := e.cfg.FrontTag(v)
			if err != nil {
				return e.die("%v", err)
			}
			front = e.cfg.Short("front", t)
			i++
		case "--closed":
			closed = true
		default:
			words = append(words, args[i])
		}
	}
	if len(words) == 0 {
		return e.die("usage: hc-hive ct find <words> [--module M] [--area A] [--front F] [--closed]")
	}
	if _, err := e.c.RegistryReady(RegistryTTL, e.err); err != nil {
		return e.die("%v", err)
	}
	reg := e.c.Registry()
	rows := Match(reg.FilterRows(reg.Rows(), mods, area, front, closed), words...)
	if len(rows) == 0 {
		fmt.Fprintln(e.out, "no candidates")
		return nil
	}
	PrintRows(e.out, rows)
	return nil
}

// --- new ----------------------------------------------------------------------------------------

// cttDesc is bash's cu_desc: the description given with --desc FILE or --desc-text TEXT. One of
// them, readable and not blank: a task nobody can read without its comments is no task.
func (e *ctEnv) cttDesc(file, text string) (string, error) {
	if file != "" && text != "" {
		return "", e.die("--desc and --desc-text: give one of them")
	}
	d := text
	if file != "" {
		var ok bool
		if d, ok = cttReadFile(file); !ok {
			return "", e.die("cannot read %s", file)
		}
	}
	// The bash version passed it through $(…), which cuts the trailing newlines of a text as well.
	d = strings.TrimRight(d, "\n")
	if strings.TrimFunc(d, isSpace) == "" {
		return "", e.die("a task needs a description (--desc FILE or --desc-text TEXT), in these sections:\n%s", e.cfg.DescTemplate())
	}
	return d, nil
}

func ctNew(e *ctEnv, args []string) error {
	var area, mods, typ, name, parent, descf, desct, status, notdup string
	for i := 0; i < len(args); i++ {
		var err error
		var v string
		switch args[i] {
		case "--area":
			if v, err = cttVal(e, args, i, "--area needs a value", false); err != nil {
				return err
			}
			if area, err = e.cfg.Tag("area", v); err != nil {
				return e.die("%v", err)
			}
		case "--module":
			if v, err = cttVal(e, args, i, "--module needs a value", false); err != nil {
				return err
			}
			if mods, err = e.cfg.Modules(v); err != nil {
				return e.die("%v", err)
			}
		case "--type":
			if v, err = cttVal(e, args, i, "--type needs a value", false); err != nil {
				return err
			}
			if typ, err = e.cfg.Tag("type", v); err != nil {
				return e.die("%v", err)
			}
		case "--name":
			if name, err = cttVal(e, args, i, "--name needs a value", false); err != nil {
				return err
			}
		case "--parent":
			if parent, err = cttVal(e, args, i, "--parent needs a value", false); err != nil {
				return err
			}
		case "--desc":
			if descf, err = cttVal(e, args, i, "--desc needs a file", false); err != nil {
				return err
			}
		case "--desc-text":
			if desct, err = cttVal(e, args, i, "--desc-text needs a text", true); err != nil {
				return err
			}
		case "--status":
			if v, err = cttVal(e, args, i, "--status needs a value", false); err != nil {
				return err
			}
			status = e.cfg.NormStatus(v)
		case "--not-dup":
			if notdup, err = cttVal(e, args, i, "--not-dup needs task ids", false); err != nil {
				return err
			}
		default:
			return e.die("ct new: unknown argument '%s'", args[i])
		}
		i++
	}
	if area == "" || mods == "" || name == "" {
		return e.die(`usage: hc-hive ct new --area A --module M[,M] --name "..." --desc FILE|--desc-text TEXT [--type T] [--parent ID] [--status S] [--not-dup ID,...]`)
	}
	desc, err := e.cttDesc(descf, desct)
	if err != nil {
		return err
	}
	front, err := e.frontTag()
	if err != nil {
		return err
	}
	if err := e.need(); err != nil {
		return err
	}
	if err := e.c.Refresh(); err != nil {
		return e.cttFail(err, "cannot search for duplicates — not creating")
	}
	reg := e.c.Registry()
	rows := reg.Rows()
	var pool []Row
	seen := map[string]bool{}
	for _, r := range append(reg.FilterRows(rows, "", e.cfg.Short("area", area), "", true), reg.FilterRows(rows, mods, "", "", true)...) {
		if !seen[r.ID] {
			seen[r.ID] = true
			pool = append(pool, r)
		}
	}
	var dups []Row
	for _, r := range Match(pool, name) {
		if !strings.Contains(","+notdup+",", ","+r.ID+",") {
			dups = append(dups, r)
		}
	}
	if len(dups) > 0 {
		e.say("tasks in the same area or modules (open, or closed in the last 30 days) look like this one — use one of them, or rerun with --not-dup <ids> once you checked they are not it:")
		PrintRows(e.err, dups)
		return exitError{1}
	}
	list := e.cfg.Get("list")
	if parent != "" {
		pt, _, err := e.c.GetTask(parent)
		if err != nil {
			return e.cttFail(err, "no parent task %s", parent)
		}
		list = string(pt.List.ID) // ClickUp puts a subtask in its parent's list
	}
	if status != "" {
		if err := e.c.StatusValid(list, status); err != nil {
			e.say("%v", err)
			return exitError{1}
		}
	}
	modTags, _ := e.cfg.TagList("module", mods)
	tags := append([]string{front, area}, modTags...)
	if typ != "" {
		tags = append(tags, typ)
	}
	for _, t := range tags {
		if err := e.c.EnsureTag(t); err != nil {
			return e.cttFail(err, "cannot create the tag '%s' in the space", t)
		}
	}
	body := struct {
		Name     string   `json:"name"`
		Tags     []string `json:"tags"`
		Markdown string   `json:"markdown_content"`
		Parent   string   `json:"parent,omitzero"`
		Status   string   `json:"status,omitzero"`
	}{name, tags, desc, parent, status}
	out, err := e.c.Call("POST", "/list/"+list+"/task", body)
	if err != nil {
		return e.cttFail(err, "task not created")
	}
	var made struct {
		ID  Str `json:"id"`
		URL Str `json:"url"`
	}
	json.Unmarshal(out, &made)
	id := string(made.ID)
	if notdup != "" {
		if err := e.c.PostComment(id, "🤖 checked before creating, not duplicates of this task: "+strings.ReplaceAll(notdup, ",", ", "), ""); err != nil {
			e.say("%v", err)
			e.say("could not record --not-dup on %s", id)
		}
	}
	fmt.Fprintf(e.out, "new: %s %s\n", id, made.URL)
	if epic := e.cfg.EpicOf(area); parent == "" && epic != "" {
		fmt.Fprintf(e.out, "hint: the epic of %s is %s — hc-hive ct set %s --parent %s\n", e.cfg.Short("area", area), epic, id, epic)
	}
	e.c.Refresh()
	return nil
}

// --- show ---------------------------------------------------------------------------------------

const collisionNote = "🤖 collision checked:"

func ctShow(e *ctEnv, args []string) error {
	if len(args) == 0 || args[0] == "" {
		return e.die("usage: hc-hive ct show <id>")
	}
	id := args[0]
	if err := e.need(); err != nil {
		return err
	}
	t, _, err := e.c.GetTask(id)
	if err != nil {
		e.say("%v", err)
		return exitError{1}
	}
	isNote := func(x Comment) bool { return strings.HasPrefix(x.Text, collisionNote) }
	comments, more, _ := e.c.Comments(id, func(all []Comment) bool {
		n := 0
		for _, x := range all {
			if !isNote(x) {
				n++
			}
		}
		return n >= 8
	})
	parent, pname := string(t.Parent), ""
	if parent != "" {
		if b, err := e.c.Call("GET", "/task/"+parent, nil); err == nil {
			var p struct {
				Name *string `json:"name"`
			}
			if json.Unmarshal(b, &p) == nil {
				pname = "null"
				if p.Name != nil {
					pname = *p.Name
				}
			}
		}
	}
	w := e.out
	closed := ""
	if t.Closed(e.cfg) {
		closed = " (closed)"
	}
	fmt.Fprintf(w, "%s  %s\n%s\nstatus:  %s%s\n", t.ID, t.Name, t.URL, t.Status.Status, closed)
	for _, k := range Kinds {
		v := strings.Join(t.Short(e.cfg, k), ", ")
		if v == "" {
			v = "-"
		}
		fmt.Fprintf(w, "%-8s %s\n", k+":", v)
	}
	var other []string
	for _, n := range t.TagNames() {
		if e.cfg.KindOf(n) == "" {
			other = append(other, n)
		}
	}
	if len(other) > 0 {
		fmt.Fprintf(w, "other:   %s\n", strings.Join(other, ", "))
	}
	pline := "parent:  " + dash(parent)
	if pname != "" {
		pline += "  " + pname
	}
	fmt.Fprintln(w, pline)
	fmt.Fprintf(w, "subtasks: %d\n", len(t.Subtasks))
	for _, s := range t.Subtasks {
		fmt.Fprintf(w, "  %s  [%s]  %s\n", s.ID, s.Status.Status, s.Name)
	}
	if prs := prLines(comments); len(prs) > 0 {
		fmt.Fprintln(w, "PRs:")
		for _, p := range prs {
			fmt.Fprintln(w, "  "+p)
		}
	}
	fmt.Fprint(w, "\n--- description\n")
	desc := ""
	if t.TextContent != nil {
		desc = *t.TextContent
	} else if t.Description != nil {
		desc = *t.Description
	}
	if desc == "" {
		desc = "(empty)"
	}
	fmt.Fprintln(w, desc)
	// Notes left by other tasks' collisions are counted on one line: listed, they push the history out.
	fmt.Fprint(w, "\n--- latest comments (oldest first)\n")
	when := func(x Comment) string { return localMinute(ms(string(x.Date))) }
	var hist, notes []Comment
	for _, x := range comments {
		if isNote(x) {
			notes = append(notes, x)
		} else {
			hist = append(hist, x)
		}
	}
	hist = hist[:min(8, len(hist))]
	if len(hist) == 0 {
		fmt.Fprintln(w, "(none)")
	}
	for i := len(hist) - 1; i >= 0; i-- {
		user := hist[i].User.Username
		if user == "" {
			user = "?"
		}
		fmt.Fprintf(w, "[%s %s] %s\n", when(hist[i]), user, hist[i].Text)
	}
	if len(notes) > 0 {
		among := ""
		if more {
			among = fmt.Sprintf(" among the %d latest comments", len(comments))
		}
		fmt.Fprintf(w, "(%d collision notes not shown%s, the latest %s)\n", len(notes), among, when(notes[0]))
	}
	return nil
}

// --- set ----------------------------------------------------------------------------------------

// cttModuleChanges is bash's cu_module_changes: '+M,-M,M' as the full tags to add and to remove.
func (e *ctEnv) cttModuleChanges(v string) (add, del []string, err error) {
	for _, m := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || isSpace(r) }) {
		if rest, ok := strings.CutPrefix(m, "-"); ok {
			t, err := e.cfg.Tag("module", rest)
			if err != nil {
				return nil, nil, e.die("%v", err)
			}
			del = append(del, t)
			continue
		}
		t, err := e.cfg.Tag("module", strings.TrimPrefix(m, "+"))
		if err != nil {
			return nil, nil, e.die("%v", err)
		}
		add = append(add, t)
	}
	return add, del, nil
}

func ctSet(e *ctEnv, args []string) error {
	if len(args) == 0 || args[0] == "" {
		return e.die("usage: hc-hive ct set <id> [--status S] [--comment TEXT|@FILE] [--desc FILE|--desc-text TEXT] [--area A] [--module +M,-M] [--type T|none] [--parent ID] [--front F]")
	}
	id, args := args[0], args[1:]
	var status, comment, area, typ, parent, front, descf, desct string
	var addMods, delMods []string
	setMods, setType, setDesc := false, false, false
	for i := 0; i < len(args); i++ {
		var err error
		var v string
		switch args[i] {
		case "--status":
			if status, err = cttVal(e, args, i, "--status needs a value", false); err != nil {
				return err
			}
		case "--comment":
			if comment, err = cttVal(e, args, i, "--comment needs a text", false); err != nil {
				return err
			}
		case "--desc":
			setDesc = true
			if descf, err = cttVal(e, args, i, "--desc needs a file", false); err != nil {
				return err
			}
		case "--desc-text":
			setDesc = true
			if desct, err = cttVal(e, args, i, "--desc-text needs a text", true); err != nil {
				return err
			}
		case "--area":
			if v, err = cttVal(e, args, i, "--area needs a value", false); err != nil {
				return err
			}
			if area, err = e.cfg.Tag("area", v); err != nil {
				return e.die("%v", err)
			}
		case "--module":
			if v, err = cttVal(e, args, i, "--module needs a value", false); err != nil {
				return err
			}
			if addMods, delMods, err = e.cttModuleChanges(v); err != nil {
				return err
			}
			setMods = true
		case "--type":
			setType = true
			if v, err = cttVal(e, args, i, "--type needs a value", false); err != nil {
				return err
			}
			typ = ""
			if v != "none" {
				if typ, err = e.cfg.Tag("type", v); err != nil {
					return e.die("%v", err)
				}
			}
		case "--parent":
			if parent, err = cttVal(e, args, i, "--parent needs a value", false); err != nil {
				return err
			}
		case "--front":
			if v, err = cttVal(e, args, i, "--front needs a value", false); err != nil {
				return err
			}
			if front, err = e.cfg.FrontTag(v); err != nil {
				return e.die("%v", err)
			}
		default:
			return e.die("ct set: unknown argument '%s'", args[i])
		}
		i++
	}
	if status+comment+area+parent+front == "" && !setMods && !setType && !setDesc {
		return e.die("ct set: nothing to change")
	}
	desc := ""
	if setDesc {
		var err error
		if desc, err = e.cttDesc(descf, desct); err != nil {
			return err
		}
	}
	if file, ok := strings.CutPrefix(comment, "@"); ok {
		var read bool
		if comment, read = cttReadFile(file); !read {
			return e.die("cannot read %s", file)
		}
	}
	if err := e.need(); err != nil {
		return err
	}
	t, _, err := e.c.GetTask(id)
	if err != nil {
		e.say("%v", err)
		return exitError{1}
	}
	if parent != "" {
		if err := e.c.SetParent(t, parent); err != nil {
			return e.cttFail(err, "parent not set")
		}
		fmt.Fprintf(e.out, "set: %s parent %s\n", id, parent)
	}
	if front != "" {
		if err := e.c.SetFront(t, front, "hc-hive ct set by front "+e.front); err != nil {
			return e.cttFail(err, "front not set")
		}
		fmt.Fprintf(e.out, "set: %s front %s\n", id, front)
	}
	if area != "" {
		if err := e.c.TagsSet(t, "area", []string{area}); err != nil {
			return e.cttFail(err, "area not set")
		}
		fmt.Fprintf(e.out, "set: %s area %s\n", id, area)
	}
	if setType {
		var want []string
		if typ != "" {
			want = []string{typ}
		}
		if err := e.c.TagsSet(t, "type", want); err != nil {
			return e.cttFail(err, "type not set")
		}
		fmt.Fprintf(e.out, "set: %s type %s\n", id, or(typ, "none"))
	}
	if setMods {
		if err := e.c.TagsChange(t, addMods, delMods); err != nil {
			return e.cttFail(err, "modules not changed")
		}
		fmt.Fprintf(e.out, "set: %s modules\n", id)
	}
	if setDesc {
		body := struct {
			Markdown string `json:"markdown_content"`
		}{desc}
		if _, err := e.c.Call("PUT", "/task/"+id, body); err != nil {
			return e.cttFail(err, "description not set")
		}
		fmt.Fprintf(e.out, "set: %s description\n", id)
	}
	if status != "" {
		if err := e.c.SetStatus(t, status); err != nil {
			return e.cttFail(err, "status not set")
		}
		fmt.Fprintf(e.out, "set: %s status %s\n", id, e.cfg.NormStatus(status))
	}
	if comment != "" {
		if err := e.c.CommentOnce(id, comment, ""); err != nil {
			return e.cttFail(err, "comment not added")
		}
		fmt.Fprintf(e.out, "set: %s comment\n", id)
	}
	return nil
}

// --- check --------------------------------------------------------------------------------------

func ctCheck(e *ctEnv, args []string) error {
	var mods, impact string
	task := "-"
	for i := 0; i < len(args); i++ {
		var err error
		var v string
		switch args[i] {
		case "--module":
			if v, err = cttVal(e, args, i, "--module needs a value", false); err != nil {
				return err
			}
			if mods, err = e.cfg.Modules(v); err != nil {
				return e.die("%v", err)
			}
		case "--impact":
			if v, err = cttVal(e, args, i, "--impact needs a value", false); err != nil {
				return err
			}
			if impact, err = e.cfg.Modules(v); err != nil {
				return e.die("%v", err)
			}
		case "--task":
			if task, err = cttVal(e, args, i, "--task needs an id", false); err != nil {
				return err
			}
		default:
			return e.die("ct check: unknown argument '%s'", args[i])
		}
		i++
	}
	if mods == "" {
		return e.die("usage: hc-hive ct check --module M[,M] [--impact M[,M]] [--task ID]")
	}
	// A max age of 0 makes every call with a token a full refresh, as the bash cu_registry_ready 0
	// did (spec flag F6): the tests pin that request count.
	if _, err := e.c.RegistryReady(0, e.err); err != nil {
		e.say("%v", err)
	}
	var prs func(string) []string
	if e.c.Ready() == nil {
		prs = e.c.PRs
	}
	claims := Claims(e.cttState(), e.front, e.drone)
	want := mods
	where := strings.ReplaceAll(mods, ",", ", ")
	if impact != "" {
		want += "," + impact
		where += " (impact " + strings.ReplaceAll(impact, ",", ", ") + ")"
	}
	rows := e.c.Registry().Rows()
	col := e.cfg.Collisions(rows, claims, task, want, false)
	info := e.cfg.Collisions(rows, claims, task, want, true)
	if len(info) > 0 {
		fmt.Fprintln(e.out, "check: for information, no drone at work on them:")
		PrintCollisions(e.out, info, prs)
	}
	if len(col) == 0 {
		fmt.Fprintf(e.out, "check: no collisions in %s\n", where)
		return nil
	}
	fmt.Fprintf(e.out, "check: collisions in %s:\n", where)
	PrintCollisions(e.out, col, prs)
	return exitError{1}
}

// --- apply --------------------------------------------------------------------------------------

// cttFields splits a line on sep into n fields as bash's `IFS=<sep> read -r` with n names does:
// missing ones are empty, the last takes the rest of the line, and a rest that is one field and a
// trailing separator loses the separator.
func cttFields(line string, sep byte, n int) []string {
	out := make([]string, n)
	for i := 0; i < n-1; i++ {
		j := strings.IndexByte(line, sep)
		if j < 0 {
			out[i] = line
			return out
		}
		out[i], line = line[:j], line[j+1:]
	}
	if l := len(line); l > 0 && line[l-1] == sep && strings.IndexByte(line[:l-1], sep) < 0 {
		line = line[:l-1]
	}
	out[n-1] = line
	return out
}

var cttTaskID = regexp.MustCompile(`^[0-9a-z]{6,}$`)

func cttSortedJoin(tags []string) string {
	s := append([]string(nil), tags...)
	sort.Strings(s)
	return strings.Join(s, ",")
}

// apply <file.tsv> [--yes] — columns: id, front, area, modules, parent, current status, new status,
// comment. An empty field changes nothing; 'modules' leaves the task with exactly those. A row whose
// current status no longer matches ClickUp is skipped; a wrong field skips only that field. Dry run
// unless --yes; a second run changes nothing. A failed write is a FAILED line, not an exit status
// (spec flag F9), as in the bash version.
func ctApply(e *ctEnv, args []string) error {
	file, yes := "", false
	for _, a := range args {
		if a == "--yes" {
			yes = true
		} else {
			file = a
		}
	}
	data, err := os.ReadFile(file)
	if file == "" || err != nil {
		return e.die("usage: hc-hive ct apply <file.tsv> [--yes]")
	}
	if err := e.need(); err != nil {
		return err
	}
	w := e.out
	nRows, nSkip, nChange := 0, 0, 0
	// The bash version turned tabs into \037 before splitting: a tab inside the comment column
	// came out as \037, and so it does here.
	text := strings.ReplaceAll(string(data), "\t", "\x1f")
	lines := strings.Split(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for _, line := range lines {
		f := cttFields(line, 0x1f, 8)
		id, front, area, mods, parent, cur, nw, comment := cttTrim(f[0]), f[1], f[2], f[3], cttTrim(f[4]), f[5], f[6], f[7]
		if id == "" || id == "id" || strings.HasPrefix(id, "#") {
			continue
		}
		nRows++
		var plan, notes []string
		t, _, err := e.c.GetTask(id)
		if err != nil {
			fmt.Fprintf(w, "SKIP %s: not found or ClickUp unavailable\n", id)
			nSkip++
			continue
		}
		now := t.StatusLow()
		cur, nw = e.cfg.NormStatus(cur), e.cfg.NormStatus(nw)
		if cur != "" && cur != now {
			fmt.Fprintf(w, "SKIP %s: status in ClickUp is '%s', the file expects '%s'\n", id, now, cur)
			nSkip++
			continue
		}
		if v := cttTrim(front); v != "" {
			if front, err = e.cfg.FrontTag(v); err != nil {
				notes = append(notes, "front: "+err.Error())
				front = ""
			}
		} else {
			front = ""
		}
		if v := cttTrim(area); v != "" {
			if area, err = e.cfg.Tag("area", v); err != nil {
				notes = append(notes, "area: "+err.Error())
				area = ""
			}
		} else {
			area = ""
		}
		var modTags []string
		if cttTrim(mods) != "" {
			if modTags, err = e.cfg.TagList("module", mods); err != nil {
				notes = append(notes, "modules: "+err.Error())
				modTags = nil
			}
		}
		switch parent {
		case "—", "–", "-":
			parent = ""
		}
		if parent != "" && !cttTaskID.MatchString(parent) {
			notes = append(notes, fmt.Sprintf("parent '%s' is not a task id", parent))
			parent = ""
		}
		if parent == id {
			parent = ""
		}
		if nw != "" && nw != now && e.c.StatusValid(string(t.List.ID), nw) != nil {
			notes = append(notes, fmt.Sprintf("status '%s' does not exist in its list", nw))
			nw = ""
		}
		if front != "" && strings.Join(t.Kind(e.cfg, "front"), ",") != front {
			plan = append(plan, "front -> "+front)
		}
		if area != "" && strings.Join(t.Kind(e.cfg, "area"), ",") != area {
			plan = append(plan, "area -> "+area)
		}
		if len(modTags) > 0 && cttSortedJoin(t.Kind(e.cfg, "module")) != cttSortedJoin(modTags) {
			plan = append(plan, "modules -> "+strings.Join(modTags, ","))
		}
		if parent != "" && string(t.Parent) != parent {
			plan = append(plan, "parent -> "+parent)
		}
		if nw != "" && nw != now {
			plan = append(plan, "status "+now+" -> "+nw)
		}
		if comment != "" {
			has, err := e.c.HasComment(id, comment, false)
			if err != nil {
				e.say("%v", err)
			}
			if !has {
				r := []rune(comment)
				plan = append(plan, "comment: "+string(r[:min(80, len(r))]))
			}
		}
		for _, n := range notes {
			fmt.Fprintf(w, "SKIP %s field — %s\n", id, n)
		}
		if len(plan) == 0 {
			continue
		}
		nChange++
		verb := "PLAN"
		if yes {
			verb = "APPLY"
		}
		fmt.Fprintf(w, "%s %s: %s\n", verb, id, strings.Join(plan, "; "))
		if !yes {
			continue
		}
		failed := func(err error, field string) {
			if err != nil {
				e.say("%v", err)
				fmt.Fprintf(w, "FAILED %s %s\n", id, field)
			}
		}
		if parent != "" {
			failed(e.c.SetParent(t, parent), "parent")
		}
		if front != "" {
			failed(e.c.TagsSet(t, "front", []string{front}), "front")
		}
		if area != "" {
			failed(e.c.TagsSet(t, "area", []string{area}), "area")
		}
		if len(modTags) > 0 {
			failed(e.c.TagsSet(t, "module", modTags), "modules")
		}
		if nw != "" {
			failed(e.c.SetStatus(t, nw), "status")
		}
		if comment != "" {
			failed(e.c.CommentOnce(id, comment, ""), "comment")
		}
	}
	dry := ""
	if !yes {
		dry = " — dry run, rerun with --yes to write"
	}
	fmt.Fprintf(w, "apply: %d rows, %d to change, %d skipped%s\n", nRows, nChange, nSkip, dry)
	return nil
}

// --- stale --------------------------------------------------------------------------------------

// cttTSV is a field as jq's @tsv writes it: the bash version printed the names it read back.
var cttTSV = strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)

// cttSwarmMarker is a hive-start or hive-report marker on a line of its own.
var cttSwarmMarker = regexp.MustCompile(`(^|\n)hive-(start|report):[^\s:]+:[0-9]+(\n|$)`)

type cttCand struct {
	id     string
	rule   int
	status string
	upd    string // date_updated as ClickUp wrote it, "0" without one: compared again before a write
	who    string
	tags   string
	name   string
}

func cttStaleRow(e *ctEnv, action, id, rule, change, idle, reason, name string) {
	fmt.Fprintf(e.out, "%-6s %-11s %-4s %-30s %-5s %s — %s\n", action, id, rule, change, idle, reason, name)
}

// stale [--yes] — tasks left lying; the coordinator runs it by hand, never a timer. Moved means
// updated, commented on, or reported on by a drone whose meta.json or brief names the task. Rule 1:
// in stale_testing, not moved for stale_testing_days -> stale_testing_to. Rule 2: in stale_hold, not
// moved for stale_hold_days and named by no brief of a drone alive or changed within those days ->
// stale_hold_to; a person's task, or one the swarm never worked on, is only listed. Only the tasks
// of the caller's front; an epic with an open subtask is never stale. Dry run unless --yes; a task
// that changed since it was read is skipped. A comment that fails after its status was set is
// printed as the command that adds it.
func ctStale(e *ctEnv, args []string) error {
	yes := false
	// Only the first argument is looked at, as in the bash version.
	if len(args) > 0 {
		switch args[0] {
		case "--yes":
			yes = true
		case "":
		default:
			return e.die("usage: hc-hive ct stale [--yes]")
		}
	}
	s1, s2 := e.cfg.List("stale_testing"), e.cfg.List("stale_hold")
	to1, to2 := e.cfg.NormStatus(e.cfg.First("stale_testing_to")), e.cfg.NormStatus(e.cfg.First("stale_hold_to"))
	d1, ok1 := e.cfg.Days("stale_testing_days")
	d2, ok2 := e.cfg.Days("stale_hold_days")
	if !ok1 || !ok2 {
		return e.die("stale_testing_days and stale_hold_days are whole days")
	}
	if to1 == "" {
		s1 = nil
	}
	if to2 == "" {
		s2 = nil
	}
	if len(s1)+len(s2) == 0 {
		return e.die("no stale rule configured (stale_testing and stale_testing_to, stale_hold and stale_hold_to)")
	}
	front, err := e.frontTag()
	if err != nil {
		return err
	}
	if err := e.need(); err != nil {
		return err
	}
	tasks, err := e.c.spaceTasks(false, 0)
	if err != nil {
		return e.cttFail(err, "cannot list the tasks of the space")
	}
	now := time.Now().Unix() * 1000
	cut1, cut2 := now-int64(d1)*86400000, now-int64(d2)*86400000
	human := e.cfg.List("stale_human_tags")
	var open []*Task
	parents := map[string]bool{}
	for _, t := range tasks {
		if !t.Closed(e.cfg) {
			open = append(open, t)
			if t.Parent != "" {
				parents[string(t.Parent)] = true
			}
		}
	}
	var cand []cttCand
	var candIDs []string
	for _, t := range open {
		if !t.HasTag(front) {
			continue
		}
		s := t.StatusLow()
		rule, cut := 0, cut1
		switch {
		case contains(s1, s):
			rule = 1
		case contains(s2, s):
			rule, cut = 2, cut2
		default:
			continue
		}
		upd := string(t.DateUpdated)
		if upd == "" {
			upd = "0"
		}
		if parents[t.ID] || ms(upd) >= cut {
			continue
		}
		var who, tags []string
		for _, a := range t.Assignees {
			who = append(who, or(a.Username, or(a.Email, string(a.ID))))
		}
		for _, g := range t.TagNames() {
			if contains(human, g) {
				tags = append(tags, g)
			}
		}
		cand = append(cand, cttCand{t.ID, rule, s, upd, cttTSV.Replace(strings.Join(who, ",")),
			cttTSV.Replace(strings.Join(tags, ",")), cttTSV.Replace(oneLine(t.Name))})
		candIDs = append(candIDs, t.ID)
	}
	refs := Refs(e.cttState(), candIDs)
	cttStaleRow(e, "action", "id", "rule", "change", "idle", "reason", "name")
	nPlan, nHand, nSkip := 0, 0, 0
	for _, k := range cand {
		rule := strconv.Itoa(k.rule)
		to, cut, days := to1, cut1, d1
		if k.rule == 2 {
			to, cut, days = to2, cut2, d2
		}
		b, err := e.c.Call("GET", "/task/"+k.id+"/comment", nil)
		var page struct {
			Comments []Comment `json:"comments"`
		}
		if err == nil && json.Unmarshal(b, &page) != nil {
			err = fmt.Errorf("GET /task/%s/comment: unreadable answer", k.id)
		}
		if err != nil {
			e.say("%v", err)
			cttStaleRow(e, "SKIP", k.id, rule, k.status, "-", "its comments cannot be read", k.name)
			nSkip++
			continue
		}
		last := ms(k.upd)
		for _, x := range page.Comments {
			last = max(last, ms(string(x.Date)))
		}
		var rep int64
		named := []string{}
		refd := false
		for _, r := range refs {
			if r.ID != k.id {
				continue
			}
			refd = true
			rep = max(rep, r.Reported*1000)
			if r.Alive || r.Changed >= cut/1000 {
				named = append(named, r.Drone)
			}
		}
		last = max(last, rep)
		since := time.Unix(last/1000, 0).Local().Format("2006-01-02")
		idle := strconv.FormatInt((now-last)/86400000, 10) + "d"
		if last >= cut {
			cttStaleRow(e, "KEEP", k.id, rule, k.status, idle, "moved on "+since, k.name)
			continue
		}
		if k.rule == 2 {
			if len(named) > 0 {
				cttStaleRow(e, "KEEP", k.id, rule, k.status, idle, "named by the brief of "+strings.Join(named, ","), k.name)
				continue
			}
			if k.who+k.tags != "" {
				var why []string
				if k.who != "" {
					why = append(why, "assigned to "+k.who)
				}
				if k.tags != "" {
					why = append(why, "tagged "+k.tags)
				}
				cttStaleRow(e, "CHECK", k.id, rule, k.status+" -> "+to+" by hand", idle, "a person's task ("+strings.Join(why, ", ")+")", k.name)
				nHand++
				continue
			}
			swarm := refd
			for _, x := range page.Comments {
				swarm = swarm || cttSwarmMarker.MatchString(x.Text)
			}
			if !swarm {
				cttStaleRow(e, "CHECK", k.id, rule, k.status+" -> "+to+" by hand", idle, "never the swarm's work (no drone names it, no hive-start or hive-report comment)", k.name)
				nHand++
				continue
			}
		}
		var t *Task
		if yes {
			if t, _, err = e.c.GetTask(k.id); err != nil {
				cttStaleRow(e, "SKIP", k.id, rule, k.status, idle, "it cannot be read", k.name)
				nSkip++
				continue
			}
			if t.StatusLow() != k.status || or(string(t.DateUpdated), "0") != k.upd {
				cttStaleRow(e, "SKIP", k.id, rule, k.status, idle, "changed in ClickUp since it was read", k.name)
				nSkip++
				continue
			}
		}
		action := "PLAN"
		if yes {
			action = "APPLY"
		}
		cttStaleRow(e, action, k.id, rule, k.status+" -> "+to, idle, "no movement since "+since, k.name)
		nPlan++
		if !yes {
			continue
		}
		if err := e.c.SetStatus(t, to); err != nil {
			e.say("%v", err)
			fmt.Fprintf(e.out, "FAILED %s status\n", k.id)
			continue
		}
		text := fmt.Sprintf("🤖 hc-hive ct stale, rule %d: '%s' with no movement since %s (over %d days)", k.rule, k.status, since, days)
		if k.rule == 2 {
			text += ", named by no drone's brief"
		}
		text += " → '" + to + "'."
		if err := e.c.CommentOnce(k.id, text, ""); err != nil {
			e.say("%v", err)
			fmt.Fprintf(e.out, "FAILED %s comment — add it with: hc-hive ct set %s --comment '%s'\n", k.id, k.id, strings.ReplaceAll(text, "'", `'\''`))
		}
	}
	dry := ""
	if !yes {
		dry = " — dry run, rerun with --yes to write"
	}
	fmt.Fprintf(e.out, "stale: %d to change, %d for a person to check, %d skipped%s\n", nPlan, nHand, nSkip, dry)
	return nil
}

// --- todo ---------------------------------------------------------------------------------------

// cttASCIILower is jq's ascii_downcase.
func cttASCIILower(s string) string {
	b := []byte(s)
	for i, ch := range b {
		if ch >= 'A' && ch <= 'Z' {
			b[i] = ch + 'a' - 'A'
		}
	}
	return string(b)
}

// cttChecklistID is the id of the task's checklist of that name (case ignored): found false when
// it has none, an error when ClickUp is down.
func cttChecklistID(c *Client, id, name string) (cl string, found bool, err error) {
	t, _, err := c.GetTask(id)
	if err != nil {
		return "", false, err
	}
	want := strings.ToLower(name)
	for _, x := range t.Checklists {
		if cttASCIILower(x.Name) == want {
			return string(x.ID), x.ID != "", nil
		}
	}
	return "", false, nil
}

// cttChecklistHas reports whether that checklist of the task holds the item; false when ClickUp
// is down.
func cttChecklistHas(c *Client, id, cl, item string) bool {
	t, _, err := c.GetTask(id)
	if err != nil {
		return false
	}
	for _, x := range t.Checklists {
		if string(x.ID) != cl {
			continue
		}
		for _, it := range x.Items {
			if it.Name == item {
				return true
			}
		}
	}
	return false
}

// todo <id> "<item>" [--checklist NAME] — adds the item to the task's checklist of that name
// (default: the config's 'checklist'), creating the checklist when the task has none. An item
// already there is not added twice, and a retry first looks whether the timed-out attempt landed.
func ctTodo(e *ctEnv, args []string) error {
	var id, item, name string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--checklist":
			v, err := cttVal(e, args, i, "--checklist needs a name", false)
			if err != nil {
				return err
			}
			name = v
			i++
		case id == "":
			id = a
		case item == "":
			item = a
		default:
			return e.die("ct todo: unexpected argument '%s'", a)
		}
	}
	item = cttTrim(item)
	name = cttTrim(or(name, e.cfg.Get("checklist")))
	if id == "" || item == "" || name == "" {
		return e.die(`usage: hc-hive ct todo <id> "<item>" [--checklist NAME]`)
	}
	if err := e.need(); err != nil {
		return err
	}
	cl, found, err := cttChecklistID(e.c, id, name)
	if err != nil {
		e.say("%v", err)
		return exitError{1}
	}
	if !found {
		body := struct {
			Name string `json:"name"`
		}{name}
		if _, err := e.c.Guarded("POST", "/task/"+id+"/checklist", body, func() bool {
			_, ok, _ := cttChecklistID(e.c.Once(), id, name)
			return ok
		}); err != nil {
			return e.cttFail(err, "checklist '%s' not created on %s", name, id)
		}
		if cl, found, err = cttChecklistID(e.c, id, name); !found {
			return e.cttFail(err, "checklist '%s' not found on %s after creating it", name, id)
		}
		fmt.Fprintf(e.out, "todo: %s new checklist '%s'\n", id, name)
	}
	if cttChecklistHas(e.c, id, cl, item) {
		fmt.Fprintf(e.out, "todo: %s already has '%s' in '%s'\n", id, item, name)
		return nil
	}
	body := struct {
		Name string `json:"name"`
	}{item}
	if _, err := e.c.Guarded("POST", "/checklist/"+cl+"/checklist_item", body, func() bool {
		return cttChecklistHas(e.c.Once(), id, cl, item)
	}); err != nil {
		return e.cttFail(err, "item not added to '%s' on %s", name, id)
	}
	fmt.Fprintf(e.out, "todo: %s + '%s' in '%s'\n", id, item, name)
	return nil
}

// --- sync ---------------------------------------------------------------------------------------

// sync — refreshes the cache and creates the taxonomy's tags missing from the space.
func ctSync(e *ctEnv, args []string) error {
	dry := false
	for _, a := range args {
		if a != "--dry-run" {
			return e.die("usage: hc-hive ct sync [--dry-run]")
		}
		dry = true
	}
	if err := e.need(); err != nil {
		return err
	}
	if dry {
		// The report sync's dry run (clickup-sync): its writes printed, none made.
		if err := e.p.SyncDryRun(e.ctx, e.c, e.out); err != nil {
			return e.die("%v", err)
		}
		return nil
	}
	for _, t := range e.cfg.AllTags() {
		if err := e.c.EnsureTag(t); err != nil {
			return e.cttFail(err, "cannot create the tag '%s' in the space", t)
		}
	}
	if err := e.c.Refresh(); err != nil {
		return e.cttFail(err, "cache not refreshed")
	}
	reg := e.c.Registry()
	n := 0
	if b, err := os.ReadFile(reg.Path); err == nil {
		n = strings.Count(string(b), "\n")
	}
	fmt.Fprintf(e.out, "sync: %d tasks in %s\n", n-1, reg.Path)
	return nil
}

// --- ack ----------------------------------------------------------------------------------------

// ack <drone> --manual "<reason>" — settles by hand a report clickup-sync could not apply (it wrote
// why in a letter): the sync stops retrying it and the reason goes to its log. Only such a report,
// and never without a reason.
func ctAck(e *ctEnv, args []string) error {
	var name, reason string
	for i := 0; i < len(args); i++ {
		if args[i] == "--manual" {
			reason = ""
			if i+1 < len(args) {
				reason = args[i+1]
				i++
			}
			continue
		}
		name = args[i]
	}
	if name == "" || strings.ReplaceAll(reason, " ", "") == "" {
		return e.die(`usage: hc-hive ct ack <drone> --manual "<what you did by hand>"`)
	}
	// The key is built the way the sync builds it from its glob, so the two always agree whatever
	// spelling HIVE_DIR has (spec flag F10).
	drones := filepath.Join(e.p.HiveDir, "drones")
	if e.front != "default" {
		drones = filepath.Join(e.p.HiveDir, "fronts", e.front, "drones")
	}
	report := filepath.Join(drones, name, "report.md")
	fi, err := os.Stat(report)
	if err != nil || !fi.Mode().IsRegular() {
		return e.die("no report for %s (%s)", name, report)
	}
	key := report + " " + strconv.FormatInt(fi.ModTime().Unix(), 10)
	unlock, err := lock.Flock(filepath.Join(e.cfg.Dir, "sync.lock"), 60*time.Second)
	if err != nil {
		return e.die("clickup-sync is busy, try again")
	}
	defer unlock()
	failed, retry := filepath.Join(e.cfg.Dir, "sync.failed"), filepath.Join(e.cfg.Dir, "sync.retry")
	if !hasLine(failed, key) && !hasLine(retry, key) {
		return e.die("the report of %s is not one clickup-sync failed on — nothing to ack", name)
	}
	dropLine(failed, key)
	dropLine(retry, key)
	addLine(filepath.Join(e.cfg.Dir, "sync.state"), key)
	addLine(filepath.Join(e.cfg.Dir, "sync.log"), fmt.Sprintf("%s ack %s/%s: %s", time.Now().Format("2006-01-02 15:04:05"), e.front, name, reason))
	fmt.Fprintf(e.out, "ack: %s — clickup-sync stops retrying this report\n", name)
	return nil
}
