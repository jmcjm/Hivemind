package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/archive"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
)

const frontUsage = "usage: hive front add <name> [description] | describe <name> <description> | rm <name> | list"

func frontCmd(app *App) *cobra.Command {
	c := &cobra.Command{
		Use:   "front add <name> [description] | describe <name> <description> | rm <name> | list",
		Short: "add, describe or remove a front",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			sub := "list"
			if len(args) > 0 {
				sub, args = args[0], args[1:]
			}
			out := cmd.OutOrStdout()
			switch sub {
			case "add":
				return app.frontAdd(out, args)
			case "describe":
				return app.frontDescribe(out, args)
			case "rm":
				return app.frontRm(out, args)
			case "list":
				app.fronts(out)
				return nil
			}
			return &ExitError{Code: 1, Msg: frontUsage}
		},
		ValidArgsFunction: Tree(app, map[string]Candidates{
			"":         static("add", "describe", "rm", "list"),
			"describe": namedFronts,
			"rm":       namedFronts,
		}),
	}
	// A description is free text: "-x" or "--" in it is not a flag.
	c.Flags().SetInterspersed(false)
	return c
}

func frontsCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "fronts",
		Short: "every front and its state",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			app.fronts(cmd.OutOrStdout())
			return nil
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
}

// frontClaudeMD is the CLAUDE.md a new front's coordinator home starts with.
func frontClaudeMD(name, desc string) string {
	if desc == "" {
		desc = "<!-- What this front is about: its repositories, its people, its boundaries. -->"
	}
	return "# Front: " + name + "\n\n" + desc + "\n\n" +
		"This session coordinates front `" + name + "` and nothing else. Its drones, its mailbox and its mail watcher\n" +
		"are its own; every other front has a coordinator of its own. The CLAUDE.md one directory up holds\n" +
		"what every coordinator shares.\n\n" +
		"- Mail reaches this session by itself (asyncRewake hook); `hive status` shows whether it listens.\n" +
		"- Every hive command acts on this front: the session carries HIVE_FRONT=" + name + ". `hive fronts` shows them all.\n" +
		"- To another front's coordinator: `hive send <front>:coord '<subject>' --body '<text>'`.\n" +
		"- Restart through `hive --front " + name + " coord-start -- --continue`, never a bare `claude --resume`.\n"
}

func rejectedFront(name string) error {
	return &ExitError{Code: 1, Msg: fmt.Sprintf("front '%s' rejected: [a-z][a-z0-9_-]{0,15}, not 'default'", name)}
}

func (app *App) frontAdd(out io.Writer, args []string) error {
	if len(args) < 1 || args[0] == "" {
		return &ExitError{Code: 1, Msg: "usage: hive front add <name> [description]"}
	}
	name, desc := args[0], strings.Join(args[1:], " ")
	m := app.Front.Machine
	if !paths.ValidFront(name) {
		return rejectedFront(name)
	}
	dir := m.FrontDir(name)
	if isDir(dir) {
		return &ExitError{Code: 1, Msg: "front " + name + " exists already"}
	}
	for _, d := range []string{"drones", "mail"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o777); err != nil {
			return &ExitError{Code: 1, Msg: "cannot create " + dir}
		}
	}
	if len(args) > 1 {
		os.WriteFile(filepath.Join(dir, "description"), []byte(desc+"\n"), 0o666)
	}
	home := filepath.Join(m.CoordHome, name)
	if err := os.MkdirAll(home, 0o777); err != nil {
		return &ExitError{Code: 1, Msg: "cannot create " + home}
	}
	if _, err := os.Stat(filepath.Join(home, "CLAUDE.md")); err != nil {
		os.WriteFile(filepath.Join(home, "CLAUDE.md"), []byte(frontClaudeMD(name, desc)), 0o666)
	}
	fmt.Fprintf(out, "front: %s created in %s\n", name, dir)
	fmt.Fprintf(out, "front: its coordinator lives in %s — write what the front is about into its CLAUDE.md\n", home)
	fmt.Fprintf(out, "front: start the coordinator in a new herdr pane: hive --front %s coord-start\n", name)
	return nil
}

// namedFront is a named front that exists, else the "unknown front" refusal.
func (app *App) namedFront(name string) (paths.Front, error) {
	m := app.Front.Machine
	if !paths.ValidFront(name) || !isDir(m.FrontDir(name)) {
		return paths.Front{}, &ExitError{Code: 1, Msg: "unknown front: " + name}
	}
	return m.Front(name), nil
}

func (app *App) frontDescribe(out io.Writer, args []string) error {
	if len(args) < 1 || args[0] == "" {
		return &ExitError{Code: 1, Msg: "usage: hive front describe <name> <description>"}
	}
	f, err := app.namedFront(args[0])
	if err != nil {
		return err
	}
	if len(args) < 2 {
		return &ExitError{Code: 1, Msg: "usage: hive front describe <name> <description>"}
	}
	// One line, read by `hive fronts` and by whatever routes outside mail to a front.
	desc := strings.Join(args[1:], " ")
	if err := os.WriteFile(f.Description, []byte(desc+"\n"), 0o666); err != nil {
		return &ExitError{Code: 1, Msg: err.Error()}
	}
	fmt.Fprintf(out, "front: %s — %s\n", f.Name, desc)
	return nil
}

func (app *App) frontRm(out io.Writer, args []string) error {
	if len(args) < 1 || args[0] == "" {
		return &ExitError{Code: 1, Msg: "usage: hive front rm <name>"}
	}
	name := args[0]
	f, err := app.namedFront(name)
	if err != nil {
		return err
	}
	ctx := context.Background()
	if entries, err := os.ReadDir(f.Drones); err == nil && len(entries) > 0 {
		return &ExitError{Code: 1, Msg: fmt.Sprintf("front %s still has drones — move them (hive move <drone> <front>) or prune them first (hive --front %s prune)", name, name)}
	}
	if unreadMail(f.Mail) {
		return &ExitError{Code: 1, Msg: fmt.Sprintf("front %s has unread mail — read it first: hive --front %s inbox", name, name)}
	}
	if mail.CoordWatched(f, time.Now()) {
		return &ExitError{Code: 1, Msg: fmt.Sprintf("front %s still has a live watcher — end its coordinator session first", name)}
	}
	// A coordinator between two listeners is still there: every hive call of its session would
	// fail on the front gone under it. Without herdr every pane reads as dead, a living
	// coordinator's too.
	if cpane := mail.CoordPane(f); cpane != "" {
		if !app.Herdr.Reachable(ctx) {
			return &ExitError{Code: 1, Msg: fmt.Sprintf("front %s has a coordinator registered in pane %s and herdr is unreachable — nothing removed", name, cpane)}
		}
		if herdr.Status(ctx, app.Herdr, cpane) != "dead" {
			return &ExitError{Code: 1, Msg: fmt.Sprintf("front %s still has its coordinator in pane %s — end that session first", name, cpane)}
		}
	}
	// Its read mail and archives are evidence: packed before the directory goes.
	m := app.Front.Machine
	if err := os.MkdirAll(m.Archive, 0o777); err != nil {
		return &ExitError{Code: 1, Msg: "cannot create " + m.Archive}
	}
	// The front's own archives (kill/prune tarballs and the report trees clean reduced them to)
	// move up to the machine's archive, where clean keeps their reports for the retention
	// period: packed inside the front's tarball they would be nobody's reports, and go with it.
	if err := liftArchives(f.Archive, m.Archive, "front-"+name+"-"); err != nil {
		return &ExitError{Code: 1, Msg: fmt.Sprintf("moving the archives of front %s to %s failed — nothing removed: %v", name, m.Archive, err)}
	}
	tgz, err := archive.TarGzUnique(filepath.Join(m.Archive, "front-"+name+"-"+time.Now().Format("20060102-150405")), m.Fronts, name)
	if err != nil {
		return &ExitError{Code: 1, Msg: fmt.Sprintf("archiving front %s failed — nothing removed", name)}
	}
	if err := os.RemoveAll(f.Dir); err != nil {
		return &ExitError{Code: 1, Msg: err.Error()}
	}
	fmt.Fprintf(out, "front: %s removed (archive %s; its coordinator's home %s stays)\n", name, tgz, filepath.Join(m.CoordHome, name))
	return nil
}

// liftArchives moves every entry of src into dst as prefix+entry (prefix+entry-2, … when that
// name is taken), never replacing anything: a file is linked under its new name before the old
// one goes, a directory is renamed, which replaces at most an empty directory.
func liftArchives(src, dst, prefix string) error {
	entries, err := os.ReadDir(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		from := filepath.Join(src, e.Name())
		fi, err := os.Lstat(from)
		if err != nil {
			return err
		}
		stem, ext := e.Name(), ""
		if strings.HasSuffix(stem, ".tar.gz") {
			stem, ext = strings.TrimSuffix(stem, ".tar.gz"), ".tar.gz"
		}
		moved := false
		for i := 1; i <= 1000 && !moved; i++ {
			to := filepath.Join(dst, prefix+stem+ext)
			if i > 1 {
				to = filepath.Join(dst, fmt.Sprintf("%s%s-%d%s", prefix, stem, i, ext))
			}
			if fi.IsDir() {
				if _, err := os.Lstat(to); err == nil {
					continue
				}
				if err := os.Rename(from, to); err != nil {
					return err
				}
				moved = true
				continue
			}
			err := os.Link(from, to)
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			if err != nil {
				return err
			}
			if err := os.Remove(from); err != nil {
				return err
			}
			moved = true
		}
		if !moved {
			return fmt.Errorf("no free name for %s in %s", e.Name(), dst)
		}
	}
	return nil
}

// unreadMail reports whether any *.json lies under a front's mail/, mail/.archive/ aside.
func unreadMail(dir string) bool {
	found := false
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && d.Name() == ".archive" && p != dir {
			return filepath.SkipDir
		}
		if strings.HasSuffix(d.Name(), ".json") && p != dir {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// fronts prints every front: its coordinator, whether it listens, its loud mail and its drones.
func (app *App) fronts(out io.Writer) {
	const row = "%-12s %-10s %-8s %-7s %-5s %-7s %-9s %s\n"
	fmt.Fprintf(out, row, "FRONT", "COORD", "STATE", "WATCH", "MAIL", "DRONES", "IN-FLIGHT", "DESCRIPTION")
	m := app.Front.Machine
	ctx := context.Background()
	for _, name := range m.FrontNames() {
		f := m.Front(name)
		coord, state, watch := mail.CoordPane(f), "-", "off"
		if remote := mail.CoordRemote(f); remote != "" {
			coord, state, watch = "@"+remote, "remote", "remote"
		} else {
			if coord != "" {
				state = herdr.Status(ctx, app.Herdr, coord)
			}
			if mail.CoordWatched(f, time.Now()) {
				watch = "live"
			}
		}
		loud := len(mail.Loud(f.Mailbox("coord"), app.watchAll()))
		drones, inflight := 0, 0
		entries, _ := os.ReadDir(f.Drones)
		for _, e := range entries {
			d := filepath.Join(f.Drones, e.Name())
			if strings.HasPrefix(e.Name(), ".") || !isFile(filepath.Join(d, "meta.json")) {
				continue
			}
			drones++
			if isFile(filepath.Join(d, "brief.md")) && !isFile(filepath.Join(d, "report.md")) && !isFile(filepath.Join(d, ".killed")) {
				inflight++
			}
		}
		desc := firstLine(f.Description, 60)
		if coord == "" {
			coord = "-"
		}
		if desc == "" {
			desc = "-"
		}
		fmt.Fprintf(out, row, name, coord, state, watch, strconv.Itoa(loud), strconv.Itoa(drones), strconv.Itoa(inflight), desc)
	}
}

func (app *App) watchAll() bool {
	v, _ := app.Config.Get("HIVE_WATCH_ALL")
	return v == "1"
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}
