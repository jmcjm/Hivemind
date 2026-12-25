package clickup

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// assign runs a brief through the gate and, once it passed, the task.assigned event: what
// 'hc-hive task' does. It returns the gate's verdict.
func (w *followWorld) assign(t *testing.T, drone, brief string) hiveplugin.BriefVerdict {
	t.Helper()
	v, err := w.p.CheckBrief(context.Background(), hiveplugin.BriefCheck{Drone: drone, Front: "default", Brief: brief})
	if err != nil {
		t.Fatal(err)
	}
	if v.Verdict == hiveplugin.VerdictRefuse {
		return v
	}
	dir := filepath.Join(w.hive, "drones", drone)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "brief.md")
	writeFile(t, path, brief)
	meta := map[string]any{}
	for k, x := range v.Meta {
		meta[k] = x
	}
	out, err := w.p.Handle(context.Background(), hiveplugin.Event{Event: hiveplugin.EventTaskAssigned, Front: "default",
		Drone: &hiveplugin.Drone{Name: drone, Front: "default", Dir: dir, Meta: meta},
		Data:  map[string]any{"brief": path, "title": drone}})
	if err != nil || out.Warning != "" {
		t.Fatalf("task.assigned of %s: %v, warning %q", drone, err, out.Warning)
	}
	return v
}

// Two briefs given one right after the other: the second gate's catch-up shows the first task
// started, and nothing caught up with the second start. 'ct find' trusted that cache for ten
// minutes and showed the second task as not started, though ClickUp had it in progress.
func TestFindShowsBothOfTwoStartsBackToBack(t *testing.T) {
	w := newFollowWorld(t)
	w.task(t, "tqone01", "backlog")
	w.task(t, "tqtwo02", "backlog")
	w.assign(t, "d1", "ClickUp: tqone01\nModules: cache\nImpact: none\n")
	w.assign(t, "d2", "ClickUp: tqtwo02\nModules: cache\nImpact: none\nCollision checked: tqone01 — other files\n")

	var out bytes.Buffer
	w.p.Stdout = &out
	if rc := w.p.Command(context.Background(), []string{"ct", "find", "task"}); rc != 0 {
		t.Fatalf("ct find: exit %d", rc)
	}
	for _, id := range []string{"tqone01", "tqtwo02"} {
		b, err := os.ReadFile(filepath.Join(w.fake, "tasks", id+".json"))
		if err != nil || !strings.Contains(string(b), "in progress") {
			t.Errorf("ClickUp does not have %s in progress: %s (%v)", id, b, err)
		}
		row := ""
		for _, l := range strings.Split(out.String(), "\n") {
			if strings.HasPrefix(l, id) {
				row = l
			}
		}
		if !strings.Contains(row, "in progress") {
			t.Errorf("ct find shows %s as %q, want it in progress", id, row)
		}
	}
}

// The gate takes a brief's lines under their Polish names with no alias in the config, next to the
// English ones and to the names the config adds.
func TestGateTakesPolishKeys(t *testing.T) {
	const collision = "\nKolizja sprawdzona: tqbusy1 — inne pliki\n"
	for _, tc := range []struct{ name, lines, refusal string }{
		{"polish", "Moduły: cache\nWpływ: brak" + collision, ""},
		{"polish, upper case, full tag, list items", "- MODUŁY: mod-cache\n- WPŁYW: Brak" + collision, ""},
		{"polish keys, english none", "Moduły: cache\nWpływ: none" + collision, ""},
		{"mixed", "Modules: cache\nWpływ: cache\nCollision checked: tqbusy1 — other files\n", ""},
		{"a module outside the taxonomy", "Moduły: cache\nWpływ: komponent UI" + collision, "is no module of the taxonomy"},
		{"an unsettled collision", "Moduły: cache\nWpływ: brak\n", "tqbusy1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newFollowWorld(t)
			w.task(t, "tqbusy1", "in progress")
			w.task(t, "tqmine1", "backlog")
			v := w.assign(t, "d1", "ClickUp: tqmine1\n"+tc.lines)
			if tc.refusal != "" {
				if v.Verdict != hiveplugin.VerdictRefuse || !strings.Contains(v.Message, tc.refusal) {
					t.Errorf("verdict %s %q, want a refusal naming %q", v.Verdict, v.Message, tc.refusal)
				}
				return
			}
			if v.Verdict == hiveplugin.VerdictRefuse {
				t.Fatalf("refused: %s", v.Message)
			}
			if v.Meta["modules"] != "cache" {
				t.Errorf("modules %q, want cache", v.Meta["modules"])
			}
		})
	}
}
