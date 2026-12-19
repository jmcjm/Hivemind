package drone

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/paths"
)

// A spawn marker older than the process its pid now names was left by a spawn that died before a
// reboot or a pid wrap: the drone is not starting.
func TestSpawningIgnoresAMarkerOlderThanItsProcess(t *testing.T) {
	dir := t.TempDir()
	f := paths.Front{Drones: dir}
	os.MkdirAll(f.DroneDir("beta"), 0o755)
	p := filepath.Join(f.DroneDir("beta"), SpawningFile)
	os.WriteFile(p, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644)
	if !Spawning(f, "beta") {
		t.Fatal("a marker written by the living process does not read as spawning")
	}
	old := time.Now().Add(-24 * time.Hour)
	os.Chtimes(p, old, old)
	if Spawning(f, "beta") {
		t.Error("a marker written before its pid's process started reads as spawning")
	}
}
