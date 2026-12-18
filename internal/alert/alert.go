// Package alert tells the human what only the human can fix, through the desktop notifier.
package alert

import (
	"context"
	"os/exec"

	"github.com/jmcjm/Hivemind/internal/herdr"
)

// Human shows title and body to the human: notify-send, then osascript (macOS) when the first is
// missing or fails, so a notify-send installed without a notification service behind it does not
// keep the alert from the notifier that works. herdr is asked only on a machine with neither:
// its "shown" means a client got the notification, and the client may drop it by its own
// [ui.toast] setting, so it cannot stand in for a desktop notifier that failed.
//
// via names the channel that took the alert; ok is false when none did, so the caller neither
// rate-limits nor reports a ping nobody saw.
func Human(ctx context.Context, h herdr.Client, title, body string) (via string, ok bool) {
	desktop := false
	if _, err := exec.LookPath("notify-send"); err == nil {
		desktop = true
		if exec.CommandContext(ctx, "notify-send", "-a", "hive", title, body).Run() == nil {
			return "notify-send", true
		}
	}
	if _, err := exec.LookPath("osascript"); err == nil {
		desktop = true
		if exec.CommandContext(ctx, "osascript", "-e", "on run argv",
			"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
			"-e", "end run", title, body).Run() == nil {
			return "osascript", true
		}
	}
	if desktop {
		return "", false
	}
	if shown, err := h.NotificationShow(ctx, title, body, "request"); err == nil && shown {
		return `herdr toast (herdr says shown; nothing is displayed when [ui.toast] delivery is "off")`, true
	}
	return "", false
}
