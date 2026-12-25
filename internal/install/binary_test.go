package install

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// box is a throwaway machine: a HOME, a directory for stand-ins of programs, without a systemd, and a build to
// install.
type box struct {
	t               *testing.T
	home, bin, hive string
	systemctlLog    string
	out, err        bytes.Buffer
}

func newBox(t *testing.T) *box {
	t.Helper()
	root := t.TempDir()
	b := &box{t: t, home: filepath.Join(root, "home"), bin: filepath.Join(root, "bin"), hive: filepath.Join(root, "hive-new"),
		systemctlLog: filepath.Join(root, "systemctl.log")}
	for _, d := range []string{b.home, b.bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	b.script("systemctl", "exit 1") // never the machine's own
	if err := os.WriteFile(b.hive, []byte("#!/bin/sh\necho test build\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *box) script(name, body string) {
	if err := os.WriteFile(filepath.Join(b.bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		b.t.Fatal(err)
	}
}

// snapshot is every entry under home: kind, mode, inode, modification time and content hash.
func (b *box) snapshot() map[string]string {
	b.t.Helper()
	snap := map[string]string{}
	filepath.WalkDir(b.home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			b.t.Fatal(err)
		}
		fi, _ := os.Lstat(p)
		st := fi.Sys().(*syscall.Stat_t)
		v := fmt.Sprintf("%s ino=%d mtime=%d", fi.Mode(), st.Ino, fi.ModTime().UnixNano())
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			l, _ := os.Readlink(p)
			v += " -> " + l
		case fi.Mode().IsRegular():
			data, _ := os.ReadFile(p)
			v += fmt.Sprintf(" %x", sha256.Sum256(data))
		}
		snap[strings.TrimPrefix(p, b.home)] = v
		return nil
	})
	return snap
}

func (b *box) read(rel string) string {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join(b.home, rel))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

func (b *box) log() string {
	data, _ := os.ReadFile(b.systemctlLog)
	return string(data)
}

// A process running the old binary keeps running, and the path names the new one.
func TestReplaceBinaryLeavesARunningProcess(t *testing.T) {
	dir := t.TempDir()
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	data, _ := os.ReadFile(sleep)
	dst := filepath.Join(dir, "hive")
	os.WriteFile(dst, data, 0o755)
	cmd := exec.Command(dst, "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	time.Sleep(100 * time.Millisecond)
	src := filepath.Join(dir, "new")
	os.WriteFile(src, []byte("#!/bin/sh\necho new\n"), 0o755)

	changed, err := ReplaceBinary(src, dst)
	if err != nil || !changed {
		t.Fatalf("ReplaceBinary: %v, changed %v", err, changed)
	}
	if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Errorf("the running process died: %v", err)
	}
	if out, _ := exec.Command(dst).Output(); string(out) != "new\n" {
		t.Errorf("the path does not run the new binary: %q", out)
	}
	if changed, _ := ReplaceBinary(src, dst); changed {
		t.Errorf("the same bytes were installed again")
	}
}
