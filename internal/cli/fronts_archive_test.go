package cli

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/archive"
)

// A report a front's prune archived stays through front rm and the next clean: the front's
// archives must not end up as an opaque member of the front's own tarball, which clean deletes.
func TestFrontRmKeepsTheFrontsArchivedReports(t *testing.T) {
	d := swarm(t)
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "drones", "zed"), 0o755)
	os.WriteFile(filepath.Join(src, "drones", "zed", "report.md"), []byte("zed's report\n"), 0o644)
	adir := filepath.Join(d, "fronts", "ops", "archive")
	os.MkdirAll(adir, 0o755)
	if err := archive.TarGz(filepath.Join(adir, "prune-20261219-010101.tar.gz"), src, "drones"); err != nil {
		t.Fatal(err)
	}
	if code, out, errs := run(t, "front", "rm", "ops"); code != 0 {
		t.Fatalf("front rm: exit %d\n%s%s", code, out, errs)
	}
	if code, out, errs := run(t, "clean"); code != 0 {
		t.Fatalf("clean: exit %d\n%s%s", code, out, errs)
	}
	found := false
	filepath.WalkDir(filepath.Join(d, "archive"), func(p string, e os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if strings.HasSuffix(p, "/drones/zed/report.md") {
			if b, _ := os.ReadFile(p); string(b) == "zed's report\n" {
				found = true
			}
		}
		if strings.HasSuffix(p, ".tar.gz") && holds(p, "drones/zed/report.md") {
			found = true
		}
		return nil
	})
	if !found {
		t.Fatal("zed's report is gone after front rm and clean")
	}
}

// holds reports whether the tarball has a member ending in name.
func holds(tgz, name string) bool {
	f, err := os.Open(tgz)
	if err != nil {
		return false
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return false
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err != nil {
			return false
		}
		if strings.HasSuffix(h.Name, name) && !strings.Contains(h.Name, ".tar.gz") {
			return true
		}
	}
}
