package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/engine/claude"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/internal/shquote"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// retireWatcher ends the local watcher of front f when its coordinator moves to another machine:
// its owner and listener marks and its heartbeat go, under the arm lock, so a letter the ssh
// forward could not deliver waits in the local mailbox for the sweep instead of waking the
// previous local session. The watcher sees it has no owner at its next pass and stops.
func retireWatcher(f paths.Front) {
	if unlock, err := lock.Flock(f.WatchLock, 5*time.Second); err == nil {
		defer unlock()
	}
	for _, p := range []string{f.WatchOwner, f.WatchFor, f.WatchBeat} {
		os.Remove(p)
	}
}

func coordCmd(app *App) *cobra.Command {
	var remote string
	c := &cobra.Command{
		Use:   "coord [--remote <ssh-host>]",
		Short: "register this pane as the coordinator",
		Long: "Registers the calling herdr pane as the coordinator of the front. With --remote, the\n" +
			"coordinator lives on another machine and coordinator mail is forwarded there over ssh.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out, f := cmd.OutOrStdout(), app.Front.Front
			// Either branch is a coordinator handover: the new coordinator learns about the
			// backlog at once, letters stranded by a dead predecessor included.
			if cmd.Flags().Changed("remote") {
				if remote == "" {
					return &ExitError{Code: 1, Msg: "usage: hive coord --remote <ssh-host>"}
				}
				if err := os.WriteFile(f.CoordRemote, []byte(remote+"\n"), 0o666); err != nil {
					return err
				}
				for _, p := range []string{f.CoordPane, f.WakeMarker("coord"), mail.StrandedMark(f)} {
					os.Remove(p)
				}
				retireWatcher(f)
				fmt.Fprintf(out, "coord: remote at %s — coord mail is forwarded over ssh\n", remote)
			} else {
				// A session coord-start started carries its front in its environment, and so do
				// its hooks: registered for another front, they would keep reading the old one.
				if app.Front.PinnedElsewhere() {
					pinned, here := paths.Label(app.Front.Inherited), f.Label()
					return &ExitError{Code: 1, Msg: fmt.Sprintf("coord: this session carries HIVE_FRONT=%s — coord-start pinned it to that front, and a running session cannot change its environment (its hooks would keep watching front %s). To coordinate front %s, start its coordinator in a pane of its own: hive --front %s coord-start", pinned, pinned, here, here)}
				}
				pane, _ := app.Herdr.PaneCurrent(context.Background())
				if err := mail.RegisterCoord(app.Front.Machine, f, pane, cmd.ErrOrStderr()); err != nil {
					return &ExitError{Code: 1, Msg: err.Error()}
				}
				tag := ""
				if f.Name != "" {
					tag = " — front " + f.Name
				}
				fmt.Fprintf(out, "coord: %s%s\n", mail.CoordPane(f), tag)
				fmt.Fprintf(out, "coord: the mail listener — %s\n", WatchArm)
			}
			if n := len(mail.List(f.Mailbox("coord"))); n > 0 {
				fmt.Fprintf(out, "coord: %d unread letter(s) waiting — run: hive inbox\n", n)
			}
			return nil
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
	c.Flags().StringVar(&remote, "remote", "", "the coordinator runs on this ssh host")
	_ = c.RegisterFlagCompletionFunc("remote", cobra.NoFileCompletions)
	c.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		if strings.Contains(err.Error(), "flag needs an argument") && strings.Contains(err.Error(), "remote") {
			return &ExitError{Code: 1, Msg: "usage: hive coord --remote <ssh-host>"}
		}
		return err
	})
	return c
}

// CoordHome is the directory a front's coordinator runs in: HIVE_COORD_DIR for the default
// front, HIVE_COORD_DIR/<front> for a named one. Claude Code loads the CLAUDE.md of every
// directory above the one it runs in, so a named front's coordinator reads the shared one first.
func CoordHome(m paths.Machine, f paths.Front) string {
	if f.Name == "" {
		return m.CoordHome
	}
	return filepath.Join(m.CoordHome, f.Name)
}

// blank reports whether s holds nothing but whitespace.
func blank(s string) bool { return strings.TrimFunc(s, unicode.IsSpace) == "" }

// styleFile is the coordinator's style card: HIVE_COORD_STYLE when set, else the front's own
// style.md, else the shared one under HIVE_COORD_DIR. A blank file is no card (a front's own,
// left empty, falls back to the shared one); an unreadable one is returned, so coord-start says
// so. ok is false when there is no card.
func (app *App) styleFile(home string) (string, bool) {
	if s, _ := app.Config.Get("HIVE_COORD_STYLE"); s != "" {
		return s, true
	}
	for _, p := range []string{filepath.Join(home, "style.md"), filepath.Join(app.Front.Machine.CoordHome, "style.md")} {
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil || !blank(string(b)) {
			return p, true
		}
	}
	return "", false
}

// CoordSettings is the settings file the coordinator session gets: the shipped
// coord-settings.json next to the binary, or, when $HIVE_DIR/coord-settings.local.json exists,
// the shipped file with the local one deep-merged over it (objects merge member by member, any
// other value of the local file replaces the shipped one), written to
// $HIVE_DIR/coord-settings.merged.json. write false computes the path without writing.
func CoordSettings(m paths.Machine, skillDir string, write bool) (string, error) {
	shipped := filepath.Join(skillDir, "coord-settings.json")
	if fi, err := os.Stat(shipped); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("coord-start: %s is missing", shipped)
	}
	local := filepath.Join(m.Dir, "coord-settings.local.json")
	lb, err := os.ReadFile(local)
	if errors.Is(err, os.ErrNotExist) {
		return shipped, nil
	}
	if err != nil {
		return "", fmt.Errorf("coord-start: cannot read %s: %v", local, err)
	}
	sb, err := os.ReadFile(shipped)
	if err != nil {
		return "", fmt.Errorf("coord-start: cannot read %s: %v", shipped, err)
	}
	base, err := pyjson.Decode(sb)
	if err != nil {
		return "", fmt.Errorf("coord-start: %s is not valid JSON: %v", shipped, err)
	}
	over, err := pyjson.Decode(lb)
	if err != nil || over.Kind != pyjson.Object {
		return "", fmt.Errorf("coord-start: %s must hold one JSON object", local)
	}
	merged := filepath.Join(m.Dir, "coord-settings.merged.json")
	if !write {
		return merged, nil
	}
	if err := tmpfile.Write(merged, ".coord-settings.", pyjson.JQ(deepMerge(base, over)), 0o600); err != nil {
		return "", fmt.Errorf("coord-start: cannot write %s: %v", merged, err)
	}
	return merged, nil
}

// deepMerge lays over on base: members of two objects merge recursively, anything else of over
// replaces base. base keeps its member order; members new in over follow in theirs.
func deepMerge(base, over *pyjson.Value) *pyjson.Value {
	if base == nil || base.Kind != pyjson.Object || over.Kind != pyjson.Object {
		return over
	}
	out := pyjson.NewObject()
	for _, m := range base.Obj {
		out.Set(m.Name, m.Value)
	}
	for _, m := range over.Obj {
		cur, _ := out.Get(m.Name)
		out.Set(m.Name, deepMerge(cur, m.Value))
	}
	return out
}

func coordStartCmd(app *App) *cobra.Command {
	var dry bool
	c := &cobra.Command{
		Use:   "coord-start [--dry-run] [-- <claude args>...]",
		Short: "start the coordinator session in this pane",
		Long: "Registers this pane as the front's coordinator and runs Claude Code in the coordinator's\n" +
			"home with the coordinator settings and, when there is one, the style card. Remote Control is\n" +
			"on, under the name hive-coord (hive-coord-<front> in a named front); -- --remote-control NAME\n" +
			"picks another. Claude Code's own flags go after --.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if d, _ := app.Config.Env("HIVE_DRONE"); d != "" {
				return &ExitError{Code: 1, Msg: "coord-start starts the coordinator — not from inside drone " + d}
			}
			var extra []string
			if at := cmd.ArgsLenAtDash(); at >= 0 {
				if at > 0 {
					return unknownCoordStartArg(args[0])
				}
				extra = args
			} else if len(args) > 0 {
				return unknownCoordStartArg(args[0])
			}
			return app.coordStart(cmd, dry, extra)
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
	c.Flags().BoolVar(&dry, "dry-run", false, "print what would run, change nothing")
	c.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		var name string
		if _, e := fmt.Sscanf(err.Error(), "unknown flag: %s", &name); e == nil {
			return unknownCoordStartArg(name)
		}
		if _, e := fmt.Sscanf(err.Error(), "unknown shorthand flag: %s", &name); e == nil {
			return unknownCoordStartArg(strings.Trim(name, "'"))
		}
		return err
	})
	return c
}

func unknownCoordStartArg(a string) error {
	return &ExitError{Code: 1, Msg: fmt.Sprintf("coord-start: unknown argument %s (claude's own flags go after --)", a)}
}

// withRemoteControl is extra with Claude Code's Remote Control on. A name given in extra stays;
// without one the session gets hc-hive's coordinator name. The name is always spelled out: it is
// optional, so a bare flag would take the argument after it.
func withRemoteControl(extra []string, f paths.Front) []string {
	name := "hive-coord"
	if f.Name != "" {
		name += "-" + f.Name
	}
	for i, a := range extra {
		if a == "--" {
			break
		}
		if a == "--remote-control" || a == "--rc" {
			if i+1 < len(extra) && !strings.HasPrefix(extra[i+1], "-") {
				return extra
			}
			return slices.Insert(slices.Clone(extra), i+1, name)
		}
		if strings.HasPrefix(a, "--remote-control=") || strings.HasPrefix(a, "--rc=") {
			return extra
		}
	}
	return append([]string{"--remote-control", name}, extra...)
}

func (app *App) coordStart(cmd *cobra.Command, dry bool, extra []string) error {
	out, errw := cmd.OutOrStdout(), cmd.ErrOrStderr()
	m, f := app.Front.Machine, app.Front.Front
	settings, err := CoordSettings(m, SkillDir(), !dry)
	if err != nil {
		return &ExitError{Code: 1, Msg: err.Error()}
	}
	home := CoordHome(m, f)
	if fi, err := os.Stat(filepath.Join(home, "CLAUDE.md")); err != nil || !fi.Mode().IsRegular() {
		fmt.Fprintf(errw, "coord-start: warning — %s/CLAUDE.md is missing; the session starts without its brief\n", home)
	}
	pane, _ := app.Herdr.PaneCurrent(context.Background())
	if pane == "" {
		return &ExitError{Code: 1, Msg: "coord-start: run it in the herdr pane that is to host the coordinator (no current pane)"}
	}
	argv := []string{"claude", "--dangerously-skip-permissions", "--model", app.Config.String("HIVE_COORD_MODEL", "opus")}
	if effort := app.Config.String("HIVE_COORD_EFFORT", ""); effort != "" {
		if err := claude.CheckEffort("HIVE_COORD_EFFORT", effort); err != nil {
			return &ExitError{Code: 1, Msg: "coord-start: " + err.Error()}
		}
		argv = append(argv, "--effort", effort)
	}
	argv = append(argv, "--settings", settings)
	// A file named on purpose and missing is a typo, not a choice to start without a card.
	if s, _ := app.Config.Get("HIVE_COORD_STYLE"); s != "" {
		if fi, err := os.Stat(s); err != nil || !fi.Mode().IsRegular() {
			return &ExitError{Code: 1, Msg: fmt.Sprintf("coord-start: HIVE_COORD_STYLE names %s, which is not a file", s)}
		}
	}
	card, style, size := "", "", 0
	if p, ok := app.styleFile(home); ok {
		style = p
		b, err := os.ReadFile(p)
		if err != nil {
			return &ExitError{Code: 1, Msg: "coord-start: cannot read the style card " + p}
		}
		size = len(b)
		limit := app.Config.Int("HIVE_COORD_STYLE_MAX", 8192)
		if size > limit {
			return &ExitError{Code: 1, Msg: fmt.Sprintf("coord-start: the style card %s is %d bytes, over the limit of %d (HIVE_COORD_STYLE_MAX) — shorten it; it rides along with every request", p, size, limit)}
		}
		// $(cat): NUL bytes and trailing newlines go. Only whitespace is no card.
		card = strings.TrimRight(strings.ReplaceAll(string(b), "\x00", ""), "\n")
		if blank(card) {
			card = ""
		} else {
			argv = append(argv, "--append-system-prompt", card)
		}
	}
	// After the card: a restart with -- --continue or --resume <id> keeps it, since the system
	// prompt is built by each start, never read back from the transcript.
	argv = append(argv, withRemoteControl(extra, f)...)
	front := f.Label()
	if dry {
		fmt.Fprintf(out, "coord-start: would register %s for front %s and run in %s:\n ", pane, front, home)
		for _, a := range append([]string{"HIVE_FRONT=" + front}, argv...) {
			fmt.Fprint(out, " "+shquote.Quote(a))
		}
		fmt.Fprintln(out)
		if card != "" {
			fmt.Fprintf(out, "coord-start: style card %s (%d bytes)\n", style, size)
		} else {
			fmt.Fprintln(out, "coord-start: no style card")
		}
		return nil
	}
	os.MkdirAll(home, 0o777)
	cfgDir, _ := app.Config.Env("CLAUDE_CONFIG_DIR")
	accounts.EnsureTrusted(m.Home, cfgDir, home)
	if err := mail.RegisterCoord(m, f, pane, errw); err != nil {
		return &ExitError{Code: 1, Msg: err.Error()}
	}
	fmt.Fprintf(out, "coord: %s — starting the coordinator of front %s in %s\n", pane, front, home)
	if card != "" {
		fmt.Fprintf(out, "coord: style card %s appended to the system prompt\n", style)
	}
	fmt.Fprintln(out, "coord: the mail listener arms itself in the new session")
	if err := os.Chdir(home); err != nil {
		return &ExitError{Code: 1, Msg: "coord-start: cannot enter " + home}
	}
	// The session, its hooks and every command it runs carry the front from here on.
	os.Setenv("HIVE_FRONT", front)
	bin, err := exec.LookPath(argv[0])
	if err != nil {
		return &ExitError{Code: 1, Msg: "coord-start: claude not found in PATH"}
	}
	return syscall.Exec(bin, argv, os.Environ())
}
