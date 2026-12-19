package drone

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/jmcjm/Hivemind/internal/paths"
)

// Archives made at the same moment for different drones each keep their own drone: none is
// overwritten by another that picked the same name in the same second.
func TestConcurrentArchivesKeepEveryDrone(t *testing.T) {
	m := paths.Machine{Dir: t.TempDir()}
	f := m.Front("")
	const n = 16
	for i := range n {
		d := f.DroneDir(fmt.Sprintf("d%d", i))
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "report.md"), []byte(fmt.Sprintf("report %d\n", i)), 0o644)
	}
	outs := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { outs[i], errs[i] = Archive(f, "prune", fmt.Sprintf("d%d", i)) })
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("archive of d%d: %v", i, errs[i])
		}
		if got := members(t, outs[i]); !got[fmt.Sprintf("drones/d%d/report.md", i)] {
			t.Errorf("%s does not hold d%d's report: %v", outs[i], i, got)
		}
	}
}

func members(t *testing.T, tgz string) map[string]bool {
	t.Helper()
	fh, err := os.Open(tgz)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	zr, err := gzip.NewReader(fh)
	if err != nil {
		t.Fatalf("%s: %v", tgz, err)
	}
	out := map[string]bool{}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		out[h.Name] = true
	}
	return out
}
