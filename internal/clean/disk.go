package clean

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DiskPath is HIVE_DISK_PATH, the filesystem the disk check watches; by default the one HIVE_DIR
// lives on. Not /: on an atomic system (Fedora Silverblue, Bazzite) / is a read-only image that
// is always 100% full, and every pass would warn about it.
func (c *Cleaner) DiskPath() string { return c.Cfg.String("HIVE_DISK_PATH", c.Machine.Dir) }

// df runs df -P with extra flags on path and returns the fields of its second line.
func df(ctx context.Context, path string, flags ...string) []string {
	out, err := exec.CommandContext(ctx, "df", append(append([]string{}, flags...), "-P", path)...).Output()
	if err != nil && len(out) == 0 {
		return nil
	}
	lines := bytes.Split(out, []byte("\n"))
	if len(lines) < 2 {
		return nil
	}
	return strings.Fields(string(lines[1]))
}

// DiskCheck sends the coordinator of the default front a letter while the disk is fuller than
// HIVE_DISK_WARN_PCT (80), at most once per HIVE_DISK_WARN_EVERY seconds (21600; the marker is
// HIVE_DIR/.disk-alert). The usage is df's own figure, read from df -P as the bash version did.
// With dry set it only says what would happen. The sweep calls it on every pass.
func (c *Cleaner) DiskCheck(ctx context.Context, dry bool) {
	path := c.DiskPath()
	f := df(ctx, path)
	if len(f) < 5 {
		return
	}
	pct, err := strconv.Atoi(strings.TrimSuffix(f[4], "%"))
	if err != nil || !digitsOnly(strings.TrimSuffix(f[4], "%")) {
		return
	}
	limit := 80
	if v, _ := c.Cfg.Get("HIVE_DISK_WARN_PCT"); v != "" && digitsOnly(v) {
		limit, _ = strconv.Atoi(v)
	}
	if pct <= limit {
		return
	}
	if dry {
		fmt.Fprintf(c.Out, "clean: %s is %d%% full (over %d%%) — the coordinator would get a letter\n", path, pct, limit)
		return
	}
	every := c.Cfg.Secs("HIVE_DISK_WARN_EVERY", 21600)
	mark := filepath.Join(c.Machine.Dir, ".disk-alert")
	if fi, err := os.Stat(mark); err == nil && c.now().Unix()-fi.ModTime().Unix() < int64(every) {
		return
	}
	touch(mark)
	body := fmt.Sprintf("%s is %d%% full, the limit is %d%%. ", path, pct, limit)
	if h := df(ctx, path, "-h"); len(h) >= 4 {
		body += fmt.Sprintf("Used %s of %s, free %s.", h[2], h[1], h[3])
	}
	body += " See what retention would free: hive clean --dry-run"
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if !c.Mail(ctx, "disk", fmt.Sprintf("disk %d%% full", pct), body) {
		os.Remove(mark)
		fmt.Fprintf(c.Out, "disk: alert NOT delivered — %d%% full\n", pct)
		return
	}
	fmt.Fprintf(c.Out, "disk: %d%% full — coordinator told\n", pct)
}

func digitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// touch creates p or sets its times to now, as `: > p` does for an empty marker.
func touch(p string) error {
	if err := os.WriteFile(p, nil, 0o666); err != nil {
		return err
	}
	now := time.Now()
	return os.Chtimes(p, now, now)
}
