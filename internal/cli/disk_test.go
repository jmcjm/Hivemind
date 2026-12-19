package cli

import (
	"strings"
	"testing"
)

// Without HIVE_DISK_PATH the disk check watches the filesystem the swarm's data lives on, not /:
// on an atomic system / is a read-only image that is always full.
func TestDiskCheckWatchesTheHiveDirByDefault(t *testing.T) {
	d := swarm(t)
	t.Setenv("HIVE_DISK_WARN_PCT", "0")
	code, out, errs := run(t, "clean", "--dry-run")
	// A filesystem at 0% says nothing even over a limit of 0: only the path checked is asserted.
	if code != 0 || strings.Contains(out, "clean: / is ") {
		t.Errorf("clean --dry-run: exit %d, checked / instead of the disk of %s\n%s%s", code, d, out, errs)
	}
}
