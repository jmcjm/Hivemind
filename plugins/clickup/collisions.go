package clickup

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// Collision is a task a drone would collide with: its status ("?" when only a drone's claim names
// it), front, the shared modules, its name and the drones at work on it.
type Collision struct {
	ID, Status, Front, Shared, Name, Drones string
}

func (x Collision) line() string {
	return strings.Join([]string{x.ID, x.Status, x.Front, x.Shared, x.Name, x.Drones}, "\t")
}

// Collisions are the tasks a drone on task self (or "-" for none) working in want (short module
// names, comma separated) would collide with: a task in an active status sharing a module, other
// than the task itself, its ancestors and its subtasks, and not an epic (a task with subtasks);
// plus the tasks living drones hold in a shared module, whatever their status, unless the cache has
// the task closed. With info, instead the tasks in an info status (status_info) that would collide
// the same way but that no living drone holds: listed, never collisions. An info task a living
// drone holds collides, whatever modules the drone's brief names.
func (c *Config) Collisions(rows []Row, claims []Claim, self, want string, info bool) []Collision {
	active, closed, infoSt := c.Statuses("active"), c.Statuses("closed"), c.Statuses("info")
	byID := map[string]Row{}
	parent := map[string]string{}
	hasChild := map[string]bool{}
	var ids []string
	for _, r := range rows {
		if r.ID == "id" {
			continue
		}
		if _, dup := byID[r.ID]; !dup {
			ids = append(ids, r.ID)
		}
		byID[r.ID] = r
		parent[r.ID] = r.Parent
		if r.Parent != "" {
			hasChild[r.Parent] = true
		}
	}
	shared := func(mods string) string {
		var out []string
		for _, m := range strings.Split(mods, ",") {
			if m != "" && strings.Contains(","+want+",", ","+m+",") && !contains(out, m) {
				out = append(out, m)
			}
		}
		return strings.Join(out, ",")
	}
	related := func(id string) bool {
		if id == self {
			return true
		}
		g := 0
		for p := parent[self]; p != ""; p = parent[p] {
			if g++; g > 50 {
				break
			}
			if p == id {
				return true
			}
		}
		for p := parent[id]; p != ""; p = parent[p] {
			if g++; g > 100 {
				break
			}
			if p == self {
				return true
			}
		}
		return false
	}
	hit, seen, drones := map[string]string{}, map[string]string{}, map[string]string{}
	for _, id := range ids {
		if related(id) || hasChild[id] {
			continue
		}
		s := shared(byID[id].Modules)
		if s == "" {
			continue
		}
		switch st := byID[id].Status; {
		case contains(active, st):
			hit[id] = s
		case contains(infoSt, st):
			seen[id] = s
		}
	}
	for _, cl := range claims {
		id := cl.Task
		if r, ok := byID[id]; id == "" || related(id) || ok && contains(closed, r.Status) {
			continue
		}
		s := shared(cl.Modules)
		if s == "" {
			s = seen[id]
		}
		if s == "" {
			continue
		}
		if h, ok := hit[id]; ok {
			for _, m := range strings.Split(s, ",") {
				if !strings.Contains(","+h+",", ","+m+",") {
					h += "," + m
				}
			}
			hit[id] = h
		} else {
			hit[id] = s
		}
		d := cl.Drone + " (front " + cl.Front + ")"
		if drones[id] == "" {
			drones[id] = d
		} else {
			drones[id] += "," + d
		}
	}
	var out []Collision
	if info {
		for id, s := range seen {
			if _, h := hit[id]; !h {
				r := byID[id]
				out = append(out, Collision{id, r.Status, r.Front, s, r.Name, ""})
			}
		}
	} else {
		for id, s := range hit {
			r, ok := byID[id]
			st := r.Status
			if !ok {
				st = "?"
			}
			out = append(out, Collision{id, st, r.Front, s, r.Name, drones[id]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].line() < out[j].line() })
	return out
}

// PrintCollisions writes collisions one a line; prs, when not nil, gives each task's pull requests.
func PrintCollisions(w io.Writer, col []Collision, prs func(id string) []string) {
	for _, x := range col {
		var p string
		if prs != nil {
			p = strings.Join(prs(x.ID), " ")
		}
		line := fmt.Sprintf("  %s  [%s]  front %s  shared modules: %s  %s", x.ID, x.Status, dash(x.Front), x.Shared, orQ(x.Name))
		if x.Drones != "" {
			line += "  — drone " + x.Drones
		}
		if p != "" {
			line += "  — PRs: " + p
		}
		fmt.Fprintln(w, line)
	}
}

func orQ(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

func ids(col []Collision) []string {
	out := make([]string, len(col))
	for i, x := range col {
		out[i] = x.ID
	}
	return out
}

// Settled is a collision a brief settled: the task, the reason and the shared modules.
type Settled struct{ ID, Reason, Shared string }

// settle checks the brief's 'Collision checked' lines: every collision needs its own line with a
// reason; a line for a task that does not collide is refused, unless the task is gone from ClickUp
// since the brief was written or listed for information only.
func settle(col []Collision, checked, gone []string, info []Collision, prs func(string) []string) ([]Settled, error) {
	colIDs := ids(col)
	var out []Settled
	for _, line := range checked {
		if line == "" {
			continue
		}
		cid, reason := splitChecked(line)
		if !contains(colIDs, cid) {
			if contains(gone, cid) || contains(ids(info), cid) {
				continue
			}
			msg := fmt.Sprintf("'Collision checked: %s' — %s is not one of the collisions", cid, cid)
			if len(col) > 0 {
				msg += " (" + strings.Join(colIDs, " ") + ")"
			}
			return nil, fmt.Errorf("%s", msg)
		}
		if reason == "" {
			return nil, fmt.Errorf("'Collision checked: %s' gives no reason — say why the work does not clash", cid)
		}
		sh := ""
		for _, x := range col {
			if x.ID == cid {
				sh = x.Shared
			}
		}
		out = append(out, Settled{cid, reason, sh})
	}
	var missing []Collision
	for _, x := range col {
		found := false
		for _, s := range out {
			found = found || s.ID == x.ID
		}
		if !found {
			missing = append(missing, x)
		}
	}
	if len(missing) == 0 {
		return out, nil
	}
	var b strings.Builder
	PrintCollisions(&b, missing, prs)
	return nil, fmt.Errorf("collision with tasks in progress:\n%sWait for them, or once you checked the work does not clash add one line per task to the brief:\n  Collision checked: <id> — <why it does not clash>", b.String())
}

// settledText is the start record's form of the settled collisions: id, reason, shared modules,
// tab separated, one a line.
func settledText(s []Settled) string {
	var b strings.Builder
	for _, x := range s {
		b.WriteString(x.ID + "\t" + x.Reason + "\t" + x.Shared + "\n")
	}
	return b.String()
}

func parseSettled(text string) []Settled {
	var out []Settled
	for _, l := range strings.Split(text, "\n") {
		f := strings.SplitN(l, "\t", 3)
		if len(f) == 0 || f[0] == "" {
			continue
		}
		for len(f) < 3 {
			f = append(f, "")
		}
		out = append(out, Settled{f[0], f[1], f[2]})
	}
	return out
}
