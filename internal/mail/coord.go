package mail

import (
	"context"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// The coordinator hears its mail through a watcher (hive watch), which touches the front's
// heartbeat file every 10 s while it listens. These are the questions the rest of hive asks
// about it.

// Listening is how fresh the heartbeat must be for a watcher to count as alive.
const Listening = 30 * time.Second

// CoordWatched reports whether some watcher listens on front f: its heartbeat is younger than
// 30 s. It says nothing about which session the watcher belongs to.
func CoordWatched(f paths.Front, now time.Time) bool {
	m, ok := mtime(f.WatchBeat)
	return ok && now.Unix()-m < int64(Listening/time.Second)
}

// CoordPane is the pane the front's coordinator is registered in, "" when none is.
func CoordPane(f paths.Front) string { return readTrimmed(f.CoordPane) }

// CoordRemote is the ssh host of a coordinator on another machine (hive coord --remote), "" for
// a local one.
func CoordRemote(f paths.Front) string { return readTrimmed(f.CoordRemote) }

// CoordBusy reports whether the coordinator is mid-turn: its pane's agent status is working.
func CoordBusy(ctx context.Context, h herdr.Client, f paths.Front) bool {
	pane := CoordPane(f)
	return pane != "" && herdr.Status(ctx, h, pane) == "working"
}

// CoordUnheard reports whether nobody has listened to front f's coordinator mail for
// HIVE_UNWATCHED_GRACE seconds (default 300). Listening counts from the latest of the live
// heartbeat, the mark a stopping watcher leaves and the coordinator's registration. A
// coordinator that was woken and is still at work (the process its watcher listened for lives,
// its pane is working) is not unheard until HIVE_MAIL_OVERDUE_BUSY (7200 s).
func CoordUnheard(ctx context.Context, cfg *config.Config, h herdr.Client, f paths.Front, now time.Time) bool {
	if CoordWatched(f, now) {
		return false
	}
	var since int64
	for _, p := range []string{f.WatchBeat, f.WatchLast, f.CoordPane} {
		if m, ok := mtime(p); ok && m > since {
			since = m
		}
	}
	quiet := now.Unix() - since
	if quiet < int64(cfg.Secs("HIVE_UNWATCHED_GRACE", 300)) {
		return false
	}
	if pid, ok := pidFile(f.WatchFor); ok && alive(pid) && CoordBusy(ctx, h, f) &&
		quiet < int64(cfg.Secs("HIVE_MAIL_OVERDUE_BUSY", 7200)) {
		return false
	}
	return true
}

// mtime is a file's modification time in whole seconds, as stat -c %Y gives it.
func mtime(p string) (int64, bool) {
	fi, err := os.Stat(p)
	if err != nil {
		return 0, false
	}
	return fi.ModTime().Unix(), true
}

// readTrimmed is $(cat file): the content without its trailing newlines, "" when unreadable.
func readTrimmed(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(b), "\n")
}

func pidFile(p string) (int, bool) {
	pid, err := strconv.Atoi(readTrimmed(p))
	return pid, err == nil && pid > 0
}

// alive is kill -0: the process exists and may be signalled.
func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// touch creates p or sets its times to now, as `: > p` and touch do for an empty marker.
func touch(p string) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	now := time.Now()
	return os.Chtimes(p, now, now)
}
