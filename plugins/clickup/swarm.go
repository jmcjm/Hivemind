package clickup

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// metaStr is a meta.json value as text.
func metaStr(m map[string]any, k string) string {
	switch v := m[k].(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

// alive reports whether a drone counts as alive. When herdr could not be asked every drone reads
// as dead; a claim is then kept rather than waived on a guess.
func alive(sw *hiveplugin.Swarm, d hiveplugin.DroneState) bool {
	return !sw.HerdrReachable || d.Status != "dead"
}

// Claim is a drone at work on a task: its front, name, task and the modules of its brief (impact
// included).
type Claim struct {
	Front, Drone, Task, Modules string
}

// Claims are the drones of every front at work on a ClickUp task, except drone exceptDrone of front
// exceptFront (the caller). A drone at work keeps its modules even when somebody moved its task on
// in ClickUp. A dead drone holds nothing, nor does one whose report, newer than its brief, says it
// is DONE or FAILED; a BLOCKED one still holds its modules.
func Claims(sw *hiveplugin.Swarm, exceptFront, exceptDrone string) []Claim {
	if sw == nil {
		return nil
	}
	var out []Claim
	for _, f := range sw.Fronts {
		for _, d := range f.Drones {
			task, mods := metaStr(d.Meta, "clickup_task"), metaStr(d.Meta, "modules")
			if task == "" || mods == "" {
				continue
			}
			if imp := metaStr(d.Meta, "impact"); imp != "" {
				mods += "," + imp
			}
			if f.Name == exceptFront && d.Name == exceptDrone {
				continue
			}
			if !alive(sw, d) {
				continue
			}
			if d.Report.Written && (strings.HasSuffix(d.Report.Status, "DONE") || strings.HasSuffix(d.Report.Status, "FAILED")) {
				continue
			}
			out = append(out, Claim{f.Name, d.Name, task, mods})
		}
	}
	return out
}

// Ref is a drone whose meta.json or brief names a task: alive or not, when its brief, meta or
// report last changed and when its report did (0: none), in unix seconds.
type Ref struct {
	ID, Drone         string
	Alive             bool
	Changed, Reported int64
}

// Refs are the drones of every front whose meta.json or brief names one of the ids.
func Refs(sw *hiveplugin.Swarm, ids []string) []Ref {
	if sw == nil || len(ids) == 0 {
		return nil
	}
	var out []Ref
	for _, f := range sw.Fronts {
		for _, d := range f.Drones {
			named := map[string]bool{}
			if t := metaStr(d.Meta, "clickup_task"); contains(ids, t) {
				named[t] = true
			}
			brief := ""
			if d.Brief != nil {
				if b, err := os.ReadFile(d.Brief.Path); err == nil {
					brief = string(b)
				}
			} else if b, err := os.ReadFile(filepath.Join(d.Dir, "brief.md")); err == nil {
				brief = string(b)
			}
			for _, id := range ids {
				if wordIn(brief, id) {
					named[id] = true
				}
			}
			if len(named) == 0 {
				continue
			}
			var changed, reported int64
			for _, n := range []string{"brief.md", "meta.json", "report.md"} {
				if fi, err := os.Stat(filepath.Join(d.Dir, n)); err == nil {
					changed = max(changed, fi.ModTime().Unix())
					if n == "report.md" {
						reported = fi.ModTime().Unix()
					}
				}
			}
			keys := make([]string, 0, len(named))
			for k := range named {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, id := range keys {
				out = append(out, Ref{id, d.Name, alive(sw, d) && metaStr(d.Meta, "pane_id") != "", changed, reported})
			}
		}
	}
	return out
}

// wordIn reports whether s holds w as a whole word (grep -w): not inside a run of letters, digits
// and underscores.
func wordIn(s, w string) bool {
	if w == "" {
		return false
	}
	word := func(b byte) bool {
		return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
	}
	for i := 0; ; {
		j := strings.Index(s[i:], w)
		if j < 0 {
			return false
		}
		j += i
		end := j + len(w)
		if (j == 0 || !word(s[j-1])) && (end == len(s) || !word(s[end])) {
			return true
		}
		i = j + 1
	}
}
