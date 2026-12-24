package clickup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// hc-hive's drones have no herdr pane. 'ct stale' must still see that one lives, or it cancels the held
// task a drone works on.
func TestRefsSeeADroneWithoutAPane(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "brief.md"), []byte("ClickUp: t1\n"), 0o666)
	sw := &hiveplugin.Swarm{HerdrReachable: true, Fronts: []hiveplugin.FrontState{{Name: "default", Drones: []hiveplugin.DroneState{
		{Drone: hiveplugin.Drone{Name: "live", Dir: dir, Meta: map[string]any{"clickup_task": "t1", "terminal": "t7"}}, Status: "idle"},
		{Drone: hiveplugin.Drone{Name: "gone", Dir: dir, Meta: map[string]any{"clickup_task": "t1"}}, Status: "dead"},
	}}}}
	refs := Refs(sw, []string{"t1"})
	if len(refs) != 2 || !refs[0].Alive || refs[1].Alive {
		t.Fatalf("refs %+v: want live alive and gone not", refs)
	}
}
