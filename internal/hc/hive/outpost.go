package hive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// An outpost is the HIVE_DIR of a coordinator's drones on another machine:
// ~/.hc-hive/from/<id of the coordinator's core>/ there, apart from that machine's own hc-hive. The
// coordinator's machine puts its own hc-hive into the outpost's bin/ and runs it through hc
// (remote.go); nothing there ever calls back. A drone's hooks, ear and mailbox are the outpost's,
// as at home. What a drone sends waits in the front's outbox until the coordinator's side takes it.

// outpostMark is the file that tells an outpost from another HIVE_DIR.
const outpostMark = ".outpost"

// outpostStale is the exit code of an outpost whose binary is not the coordinator's.
const outpostStale = 75

// linkItemLimit bounds one letter and one report on their way; linkBatch what one answer carries
// (the core passes on 8 MB, base64 included).
const (
	linkItemLimit = 1 << 20
	linkBatch     = 4 << 20
)

// letterName is a letter's file name: when it was written and who wrote it.
var letterName = regexp.MustCompile(`^[0-9]{16,20}-([^/\x00]{1,200})\.json$`)

// letterFrom is who wrote the letter a file name is of; false for a name that is no letter's, or that
// JSON cannot carry.
func letterFrom(name string) (string, bool) {
	m := letterName.FindStringSubmatch(name)
	if m == nil || !utf8.ValidString(name) {
		return "", false
	}
	return m[1], true
}

// taskRequest asks an outpost to check or prepare a drone.
type taskRequest struct {
	Front string `json:"front"`
	Drone string `json:"drone"`
	// Running is a drone that only gets a new brief.
	Running bool        `json:"running"`
	Options TaskOptions `json:"options"`
	// Settings are the coordinator's hive settings a drone there works with.
	Settings map[string]string `json:"settings"`
	// Prompt is what the coordinator's side adds to the drone's system prompt.
	Prompt string `json:"prompt"`
	Brief  []byte `json:"brief"`
}

type checkAnswer struct {
	// Dir is the drone's directory there.
	Dir      string   `json:"dir"`
	Account  string   `json:"account"`
	Notes    string   `json:"notes"`
	Warnings []string `json:"warnings"`
}

// prepareAnswer is what the coordinator's core has to start.
type prepareAnswer struct {
	SessionID string            `json:"session_id"`
	Argv      []string          `json:"argv"`
	Env       map[string]string `json:"env"`
}

// linkLetter is a letter on its way, as the file it is.
type linkLetter struct {
	To   string `json:"to,omitempty"` // the mailbox it is for; of a letter from the outpost, inside it
	Name string `json:"name"`
	Data []byte `json:"data,omitempty"`
}

// linkRequest is the coordinator's half of an exchange of mail. Every part may be repeated: a letter
// is a file with a name that stays, and one that arrived before is passed over.
type linkRequest struct {
	Front   string       `json:"front"`
	Letters []linkLetter `json:"letters"`
	// Acked are the outpost's letters that are safe on the coordinator's side.
	Acked []string `json:"acked"`
	// Held are those it has seen and cannot place yet: they stay, and are no news.
	Held []string `json:"held"`
	// Pending are the letters no drone is known to have read.
	Pending []linkLetter `json:"pending"`
	// Reports has the stamp of the last report taken from each drone.
	Reports map[string]string `json:"reports"`
	// WaitMS is how long to wait for news when there is none.
	WaitMS int64 `json:"wait_ms"`

	// left are the letters that do not go with this request.
	left []linkLetter
}

type linkAnswer struct {
	Letters []linkLetter `json:"letters"`
	// Read are the pending letters a drone has read, Missing those the outpost does not have.
	Read    []linkLetter          `json:"read"`
	Missing []linkLetter          `json:"missing"`
	Reports map[string]linkReport `json:"reports"`
}

// linkReport is a drone's report.md; Stamp tells one version of the file from another.
type linkReport struct {
	Stamp string `json:"stamp"`
	Data  []byte `json:"data"`
}

// Outpost runs `hc-hive outpost check|prepare|link <sha256 of the coordinator's hc-hive>` in an
// outpost: a request on stdin, its answer on stdout, both JSON. A refusal is an ExitError.
func Outpost(args []string, stdin io.Reader, stdout io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return Die("outpost: %v", err)
	}
	dir := filepath.Dir(filepath.Dir(exe))
	if len(args) != 2 || filepath.Base(filepath.Dir(dir)) != "from" {
		return &ExitError{Code: 2, Msg: "outpost: hc-hive runs this on another machine by itself"}
	}
	if sum, err := fileSum(exe); err != nil || sum != args[1] {
		return &ExitError{Code: outpostStale, Msg: "outpost: another hc-hive than the coordinator's"}
	}
	in, err := io.ReadAll(stdin)
	if err != nil {
		return Die("outpost: %v", err)
	}
	var t taskRequest
	var l linkRequest
	switch args[0] {
	case "check", "prepare":
		err = json.Unmarshal(in, &t)
		for k, v := range t.Settings {
			os.Setenv(k, v)
		}
		// The drone's own hc-hive calls have to reach this binary, not one this machine has.
		os.Setenv("PATH", filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
	case "link":
		err = json.Unmarshal(in, &l)
	default:
		return &ExitError{Code: 2, Msg: "outpost: unknown request " + args[0]}
	}
	if err != nil {
		return Die("outpost: unreadable request: %v", err)
	}
	os.Setenv("HIVE_DIR", dir)
	e, err := Load(os.Getenv, io.Discard, io.Discard)
	if err != nil {
		return err
	}
	if err := e.UseFront(t.Front+l.Front, true, true); err != nil {
		return err
	}
	var ans any
	switch args[0] {
	case "check":
		ans, err = e.outpostCheck(&t)
	case "prepare":
		ans, err = e.outpostPrepare(&t)
	case "link":
		ans, err = e.outpostLink(&l)
	}
	if err != nil {
		return err
	}
	return json.MarshalWrite(stdout, ans)
}

// fileSum is the sha256 of a file, in hex.
func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// inOutpost reports whether this HIVE_DIR is an outpost: its coordinator is on another machine.
func (e *Env) inOutpost() bool { return regularFile(filepath.Join(e.Machine.Dir, outpostMark)) }

// outbox holds the letters of an outpost's front for the coordinator's side, which delivers them.
func (e *Env) outbox() string { return filepath.Join(e.Front.Dir, "mail", ".out") }

// post puts a letter from drone from into the outbox, for the address to as send takes it.
func (e *Env) post(from, to, kind, subject, body string) error {
	l := mail.Letter{From: from, To: to, Kind: kind, Subject: subject, Body: body}
	if n := len(l.Encode()); n > linkItemLimit {
		return fmt.Errorf("the letter is %d bytes; one to another machine takes up to %d", n, linkItemLimit)
	}
	_, err := mail.Put(e.outbox(), l)
	return err
}

// outpostCheck refuses a drone that could not work here. It changes nothing.
func (e *Env) outpostCheck(r *taskRequest) (*checkAnswer, error) {
	if why := nameProblem(r.Drone); why != "" {
		return nil, Die("invalid drone name %q: %s", r.Drone, why)
	}
	a := &checkAnswer{Dir: e.Front.DroneDir(r.Drone)}
	if r.Running {
		return a, nil
	}
	if dir, ok := e.tuiDrone(r.Drone); ok {
		return nil, Die("drone name %s is taken there by today's hive (%s): the gate tells drones apart by name; pick another", r.Drone, dir)
	}
	if !filepath.IsAbs(r.Options.Cwd) || !isDir(r.Options.Cwd) {
		return nil, Die("no directory %s there", r.Options.Cwd)
	}
	if _, err := exec.LookPath("claude"); err != nil {
		return nil, Die("no claude in PATH there (%s)", os.Getenv("PATH"))
	}
	var said bytes.Buffer
	e.Out, e.Err = &said, &said
	label, dir, err := claudeEngine{}.account(e, r.Drone, r.Options)
	if err != nil {
		return nil, Die("%s%v", said.String(), err)
	}
	a.Account, a.Notes = label, said.String()
	login, home := "claude", dir
	if dir == "" {
		home = filepath.Join(e.Machine.Home, ".claude")
	} else {
		login = "CLAUDE_CONFIG_DIR=" + dir + " claude"
	}
	if !accounts.Onboarded(accounts.ConfigFile(e.Machine.Home, normalAccount(label))) {
		return nil, Die("account %s never finished Claude Code's onboarding there: run %s in a terminal on that machine once", label, login)
	}
	ctx, cancel := e.ctx()
	defer cancel()
	status := onAccount([]string{"claude", "auth", "status"}, dir)
	cmd := exec.CommandContext(ctx, status[0], status[1:]...)
	if dir != "" {
		cmd.Env = append(os.Environ(), "CLAUDE_CONFIG_DIR="+dir)
	}
	if err := cmd.Run(); err != nil {
		return nil, Die("account %s is not logged in there (claude auth status: %v): run %s auth login on that machine", label, err, login)
	}
	if !regularFile(filepath.Join(home, "CLAUDE.md")) {
		a.Warnings = append(a.Warnings, "no "+filepath.Join(home, "CLAUDE.md")+" there: the drone works without your global instructions")
	}
	return a, nil
}

// outpostPrepare installs the brief, and for a drone about to start everything its terminal needs.
func (e *Env) outpostPrepare(r *taskRequest) (*prepareAnswer, error) {
	dir := e.Front.DroneDir(r.Drone)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return nil, Die("%v", err)
	}
	if err := os.WriteFile(filepath.Join(e.Machine.Dir, outpostMark), nil, 0o644); err != nil {
		return nil, Die("%v", err)
	}
	if err := e.installBrief(r.Drone, r.Brief); err != nil {
		return nil, err
	}
	if r.Running {
		return &prepareAnswer{}, nil
	}
	if err := e.retireTaskLetters(r.Drone); err != nil {
		return nil, Die("cannot archive an earlier task letter: %v", err)
	}
	accDir, err := accounts.AccountDir(e.Machine.Home, normalAccount(r.Options.Account))
	if err != nil {
		return nil, Die("%v", err)
	}
	e.texts = map[string]string{hiveplugin.SlotSystemPrompt: r.Prompt}
	s := &Session{Name: r.Drone, Role: RoleDrone, Prompt: taskPrompt(dir), Cwd: r.Options.Cwd,
		Account: accounts.Label(normalAccount(r.Options.Account)), Task: brief.Title(r.Brief), Started: e.Now().Format(time.RFC3339)}
	l, err := claudeEngine{}.start(e, s, r.Options, accDir)
	if err != nil {
		return nil, err
	}
	// On record before the terminal runs: its first hook reads it.
	if err := writeSession(e.metaPath(r.Drone), s); err != nil {
		return nil, Die("cannot record the drone: %v", err)
	}
	env := e.droneEnv(r.Drone, l)
	for k, v := range r.Settings {
		env[k] = v
	}
	return &prepareAnswer{SessionID: s.SessionID, Argv: l.argv, Env: env}, nil
}

// outpostLink is one exchange of mail: it takes in what the coordinator's side sent, then answers
// with what is new here, waiting for some.
func (e *Env) outpostLink(r *linkRequest) (*linkAnswer, error) {
	arch, out := e.Front.MailArchive, e.outbox()
	for _, l := range r.Letters {
		if _, err := e.takeIn(l.To, l.Name, l.Data); err != nil {
			return nil, Die("cannot deliver a letter to %s: %v", l.To, err)
		}
	}
	for _, n := range r.Acked {
		if _, ok := letterFrom(n); ok {
			if err := os.Remove(filepath.Join(out, n)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, Die("%v", err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(r.WaitMS)*time.Millisecond)
	defer cancel()
	for {
		a := &linkAnswer{Reports: map[string]linkReport{}}
		for _, l := range r.Pending {
			switch {
			case regularFile(filepath.Join(arch, l.Name)):
				a.Read = append(a.Read, l)
			case !regularFile(filepath.Join(e.Front.Mailbox(l.To), l.Name)) && !regularFile(filepath.Join(arch, l.Name)): // looked at again: it may have been read just now
				a.Missing = append(a.Missing, l)
			}
		}
		if err := e.gather(a, r); err != nil {
			return nil, err
		}
		if len(a.Letters)+len(a.Read)+len(a.Missing)+len(a.Reports) > 0 || ctx.Err() != nil {
			return a, nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// gather adds to a the outbox's letters but for those held, and the reports whose stamps r does not
// know, up to a batch: a letter never goes ahead of its sender's report. What is no letter by
// its name, or no file to read, is left alone: it must not hold up the rest.
func (e *Env) gather(a *linkAnswer, r *linkRequest) error {
	known := r.Reports
	size := 0
	report := func(drone string) {
		stamp, asked := known[drone]
		if _, has := a.Reports[drone]; has || !asked {
			return
		}
		if r := readReport(filepath.Join(e.Front.DroneDir(drone), "report.md")); r.Stamp != "" && r.Stamp != stamp {
			a.Reports[drone] = r
			size += len(r.Data)
		}
	}
	letters, err := mail.ListErr(e.outbox())
	if err != nil {
		return Die("%v", err)
	}
	for _, p := range letters {
		if size > linkBatch {
			return nil
		}
		name := filepath.Base(p)
		from, ok := letterFrom(name)
		if !ok || slices.Contains(r.Held, name) || !regularFile(p) {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		report(from)
		a.Letters = append(a.Letters, linkLetter{Name: name, Data: b[:min(len(b), linkItemLimit+1)]})
		size += len(b)
	}
	for drone := range known {
		if size > linkBatch {
			return nil
		}
		report(drone)
	}
	return nil
}

// readReport reads a report, cut at the limit; no Stamp when there is none to read.
func readReport(path string) linkReport {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return linkReport{}
	}
	f, err := os.Open(path)
	if err != nil {
		return linkReport{}
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, linkItemLimit+1))
	if err != nil {
		return linkReport{}
	}
	if len(b) > linkItemLimit {
		tail := fmt.Sprintf("\n\n[cut here: the report is %d bytes, all of it is in %s on the drone's machine]\n", fi.Size(), path)
		b = append(b[:linkItemLimit-len(tail)], tail...)
	}
	return linkReport{Stamp: fmt.Sprintf("%d %d", fi.ModTime().UnixNano(), fi.Size()), Data: b}
}

// takeIn puts a letter that came over a link into who's mailbox under its own name, unless it is
// there or was read already; it reports whether it is new. Exchanges overlap: the lock keeps one from
// putting back what another delivered and the reader took between the look and the write.
func (e *Env) takeIn(who, name string, data []byte) (bool, error) {
	if _, ok := letterFrom(name); !ok || !paths.Component(who) {
		return false, fmt.Errorf("%q for %q is no letter", name, who)
	}
	unlock, err := lock.Flock(filepath.Join(e.Front.Dir, ".take-in.lock"), 10*time.Second)
	if err != nil {
		return false, err
	}
	defer unlock()
	box := e.Front.Mailbox(who)
	if regularFile(filepath.Join(box, name)) || regularFile(filepath.Join(e.Front.MailArchive, name)) {
		return false, nil
	}
	if err := os.MkdirAll(box, 0o777); err != nil {
		return false, err
	}
	return true, tmpfile.Write(filepath.Join(box, name), ".tmp.", data, 0o644)
}
