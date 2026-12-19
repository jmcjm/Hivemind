// Package schedule runs one-off scheduled watches (hive schedule): a command a coordinator sets up
// for one task, run by a systemd user timer until an end date, that mails one front's
// coordinator only when it finds something.
//
// A job lives in HIVE_DIR/schedule/<name>/: job.json (what to run, written once by add),
// state.json (the last run), .lock (one run at a time). Its units are
// hive-schedule-<name>.timer and .service in the user's systemd directory; the service runs
// `hive schedule run <name>`.
//
// A run mails when the command printed something on stdout or exited with one of the job's
// mail-exit codes. The first non-blank line of stdout is the subject, the rest the body. After
// the end date the next run sends a final letter instead and disables the timer.
package schedule

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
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
	"strconv"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// NameRE is what a job may be called: a systemd unit name part and a directory name.
var NameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// DateLayout is the end date's format.
const DateLayout = "2006-01-02"

// Job is job.json.
type Job struct {
	Name     string   `json:"name"`
	Front    string   `json:"front"` // "" for the default front
	Calendar string   `json:"calendar"`
	Cwd      string   `json:"cwd"`
	Command  []string `json:"command"`
	Until    string   `json:"until,omitempty"` // YYYY-MM-DD, the last day it runs
	MailExit []int    `json:"mail_exit,omitempty"`
	From     string   `json:"from"`
	Path     string   `json:"path,omitempty"` // PATH of the add, the run's PATH
	Created  string   `json:"created"`
}

// State is state.json.
type State struct {
	LastRun  string `json:"last_run,omitempty"`
	LastExit int    `json:"last_exit"`
	Mailed   bool   `json:"mailed"`
	// FinalMailed: the end-date letter was delivered. Ended: and the timer is disabled too.
	FinalMailed bool `json:"final_mailed,omitempty"`
	Ended       bool `json:"ended,omitempty"`
}

// Mailer delivers a letter to the coordinator of front as sender from; false when it failed.
type Mailer func(ctx context.Context, front, from, subject, body string) bool

// Scheduler manages the jobs of one machine.
type Scheduler struct {
	Dir      string // HIVE_DIR/schedule
	UnitDir  string // the user's systemd unit directory
	Hive     string // the hive binary the service runs
	HiveDir  string // HIVE_DIR, passed to the service
	Mail     Mailer
	Out, Err io.Writer
	// Systemctl is the systemctl program; "systemctl" from PATH when empty.
	Systemctl string
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// UnitDir is where systemd looks for user units: $XDG_CONFIG_HOME/systemd/user, else
// ~/.config/systemd/user.
func UnitDir(home string) string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "systemd", "user")
	}
	return filepath.Join(home, ".config", "systemd", "user")
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Unit is the base name of a job's units.
func Unit(name string) string { return "hive-schedule-" + name }

func (s *Scheduler) jobDir(name string) string { return filepath.Join(s.Dir, name) }

// lockJob takes the job's lock, HIVE_DIR/schedule/.<name>.lock: outside the job's directory, so
// that removing a job never unlinks the lock a running or a new job holds. Add, Remove and Run
// all take it. ok is false when another holds it.
func (s *Scheduler) lockJob(name string) (unlock func(), ok bool, err error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return nil, false, err
	}
	return lock.TryFlock(filepath.Join(s.Dir, "."+name+".lock"))
}

func (s *Scheduler) systemctl(ctx context.Context, args ...string) (string, error) {
	bin := s.Systemctl
	if bin == "" {
		bin = "systemctl"
	}
	var out, errb bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, append([]string{"--user"}, args...)...)
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil && errb.Len() > 0 {
		err = fmt.Errorf("%w: %s", err, strings.TrimSpace(errb.String()))
	}
	return out.String(), err
}

// Load reads job.json of name.
func (s *Scheduler) Load(name string) (*Job, error) {
	if !NameRE.MatchString(name) {
		return nil, fmt.Errorf("schedule: '%s' is not a job name ([a-z][a-z0-9_-]{0,31})", name)
	}
	data, err := os.ReadFile(filepath.Join(s.jobDir(name), "job.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("schedule: no job %s — see hive schedule list", name)
	}
	if err != nil {
		return nil, err
	}
	var j Job
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, fmt.Errorf("schedule: %s/job.json is unreadable: %v", name, err)
	}
	switch {
	case j.Name != name:
		return nil, fmt.Errorf("schedule: %s/job.json names job '%s'", name, j.Name)
	case len(j.Command) == 0 || j.Command[0] == "":
		return nil, fmt.Errorf("schedule: %s/job.json has no command", name)
	case j.Cwd == "":
		return nil, fmt.Errorf("schedule: %s/job.json has no working directory", name)
	}
	return &j, nil
}

func (s *Scheduler) state(name string) State {
	var st State
	data, err := os.ReadFile(filepath.Join(s.jobDir(name), "state.json"))
	if err == nil {
		json.Unmarshal(data, &st)
	}
	return st
}

func writeJSON(path string, v any) error {
	data, err := json.Marshal(v, jsontext.Multiline(true), jsontext.WithIndent(" "), jsontext.EscapeForHTML(false))
	if err != nil {
		return err
	}
	return tmpfile.Write(path, ".tmp.", append(data, '\n'), 0o600)
}

// Add creates job j and starts its timer. The calendar is checked with systemd-analyze when it is
// installed; an existing job of the same name is refused.
func (s *Scheduler) Add(ctx context.Context, j Job) error {
	if !NameRE.MatchString(j.Name) {
		return fmt.Errorf("schedule: '%s' is not a job name ([a-z][a-z0-9_-]{0,31})", j.Name)
	}
	if strings.TrimSpace(j.Calendar) == "" || strings.ContainsAny(j.Calendar, "\n\r") {
		return errors.New("schedule: --on needs a systemd calendar expression, e.g. 'Mon..Fri 07:00' or daily")
	}
	if len(j.Command) == 0 || j.Command[0] == "" {
		return errors.New("usage: hive schedule add <name> --on <calendar> [--cwd DIR] [--until YYYY-MM-DD] [--mail-exit N,…] [--from ID] -- <command> [args…]")
	}
	for _, a := range append(append([]string{}, j.Command...), j.Cwd, j.Path, j.From) {
		if strings.ContainsAny(a, "\n\r") {
			return errors.New("schedule: the command, --cwd and --from must not hold a line break")
		}
	}
	if j.Until != "" {
		if _, err := time.ParseInLocation(DateLayout, j.Until, time.Local); err != nil {
			return fmt.Errorf("schedule: --until takes a date YYYY-MM-DD, not '%s'", j.Until)
		}
	}
	if fi, err := os.Stat(j.Cwd); err != nil || !fi.IsDir() {
		return fmt.Errorf("schedule: --cwd %s is not a directory", j.Cwd)
	}
	exists := fmt.Errorf("schedule: job %s exists — remove it first: hive schedule rm %s", j.Name, j.Name)
	if _, err := os.Stat(s.jobDir(j.Name)); err == nil {
		return exists
	}
	if an, err := exec.LookPath("systemd-analyze"); err == nil {
		if out, err := exec.CommandContext(ctx, an, "calendar", j.Calendar).CombinedOutput(); err != nil {
			return fmt.Errorf("schedule: systemd does not take the calendar '%s': %s", j.Calendar, strings.TrimSpace(string(out)))
		}
	}
	if j.From == "" {
		j.From = j.Name
	}
	j.Created = s.now().Format(time.RFC3339)
	unlock, ok, err := s.lockJob(j.Name)
	if err != nil {
		return err
	}
	if !ok {
		return exists
	}
	defer unlock()
	// Created exclusively: of two adds of one name only one gets the directory, and only that
	// one may remove it again when its install fails.
	if err := os.Mkdir(s.jobDir(j.Name), 0o700); errors.Is(err, fs.ErrExist) {
		return exists
	} else if err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(s.jobDir(j.Name), "job.json"), j); err != nil {
		os.RemoveAll(s.jobDir(j.Name))
		return err
	}
	if err := s.install(ctx, j); err != nil {
		s.uninstall(ctx, j.Name)
		os.RemoveAll(s.jobDir(j.Name))
		return err
	}
	until := ""
	if j.Until != "" {
		until = ", until " + j.Until
	}
	fmt.Fprintf(s.Out, "schedule: %s on '%s'%s in %s, mails coord of front %s as %s\n", j.Name, j.Calendar, until, j.Cwd, label(j.Front), j.From)
	return nil
}

func label(front string) string {
	if front == "" {
		return "default"
	}
	return front
}

// unitQuote quotes a word for a unit file's ExecStart/Environment: double quotes, with \ " and
// % (a systemd specifier) escaped.
func unitQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`)
	return `"` + r.Replace(s) + `"`
}

// UnitFiles are the service and the timer of job j, the service running s.Hive. hive install
// renders them again for every job, so that a job made by a hive elsewhere runs the installed one.
func (s *Scheduler) UnitFiles(j Job) (service, timer []byte) {
	env := "Environment=" + unitQuote("HIVE_DIR="+s.HiveDir) + "\n"
	if j.Path != "" {
		env += "Environment=" + unitQuote("PATH="+j.Path) + "\n"
	}
	service = []byte("[Unit]\nDescription=hive schedule " + j.Name + "\n\n[Service]\nType=oneshot\n" + env +
		"ExecStart=" + unitQuote(s.Hive) + " schedule run " + j.Name + "\n")
	timer = []byte("[Unit]\nDescription=hive schedule " + j.Name + "\n\n[Timer]\nOnCalendar=" + j.Calendar +
		"\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n")
	return service, timer
}

func (s *Scheduler) install(ctx context.Context, j Job) error {
	if err := os.MkdirAll(s.UnitDir, 0o755); err != nil {
		return err
	}
	u := Unit(j.Name)
	service, timer := s.UnitFiles(j)
	if err := tmpfile.Write(filepath.Join(s.UnitDir, u+".service"), ".tmp.", service, 0o644); err != nil {
		return err
	}
	if err := tmpfile.Write(filepath.Join(s.UnitDir, u+".timer"), ".tmp.", timer, 0o644); err != nil {
		return err
	}
	if _, err := s.systemctl(ctx, "daemon-reload"); err != nil {
		return fmt.Errorf("schedule: systemctl --user daemon-reload failed: %v", err)
	}
	if _, err := s.systemctl(ctx, "enable", "--now", u+".timer"); err != nil {
		return fmt.Errorf("schedule: systemctl --user enable --now %s.timer failed: %v", u, err)
	}
	return nil
}

func (s *Scheduler) uninstall(ctx context.Context, name string) {
	u := Unit(name)
	s.systemctl(ctx, "disable", "--now", u+".timer")
	os.Remove(filepath.Join(s.UnitDir, u+".timer"))
	os.Remove(filepath.Join(s.UnitDir, u+".service"))
	s.systemctl(ctx, "daemon-reload")
}

// Remove stops and deletes job name: its timer, its units and its directory.
func (s *Scheduler) Remove(ctx context.Context, name string) error {
	if _, err := s.Load(name); err != nil {
		if !NameRE.MatchString(name) {
			return err
		}
		if _, serr := os.Stat(s.jobDir(name)); serr != nil {
			return err
		}
	}
	unlock, ok, err := s.lockJob(name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("schedule: %s is running or being changed — try again when it is done", name)
	}
	defer unlock()
	s.uninstall(ctx, name)
	if err := os.RemoveAll(s.jobDir(name)); err != nil {
		return err
	}
	fmt.Fprintf(s.Out, "schedule: %s removed\n", name)
	return nil
}

// Names lists the jobs, sorted.
func (s *Scheduler) Names() []string {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && NameRE.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out
}

// List prints one line per job: its front, calendar, end date, last run with its exit code, the
// next run as systemd has it, and the command.
func (s *Scheduler) List(ctx context.Context) {
	names := s.Names()
	if len(names) == 0 {
		fmt.Fprintln(s.Out, "schedule: no jobs")
		return
	}
	fmt.Fprintf(s.Out, "%-16s %-10s %-20s %-10s %-24s %-28s %s\n", "JOB", "FRONT", "CALENDAR", "UNTIL", "LAST", "NEXT", "COMMAND")
	for _, n := range names {
		j, err := s.Load(n)
		if err != nil {
			fmt.Fprintf(s.Out, "%-16s %s\n", n, err)
			continue
		}
		st := s.state(n)
		last := "-"
		if st.LastRun != "" {
			if t, err := time.Parse(time.RFC3339, st.LastRun); err == nil {
				last = t.Local().Format("2006-01-02 15:04") + " exit " + strconv.Itoa(st.LastExit)
			}
		}
		next := "-"
		if st.Ended {
			next = "ended"
		} else if out, err := s.systemctl(ctx, "show", Unit(n)+".timer", "--property=NextElapseUSecRealtime", "--value"); err == nil {
			if v := strings.TrimSpace(out); v != "" && v != "n/a" && v != "0" {
				next = v
			}
		}
		until := j.Until
		if until == "" {
			until = "-"
		}
		fmt.Fprintf(s.Out, "%-16s %-10s %-20s %-10s %-24s %-28s %s\n", n, label(j.Front), j.Calendar, until, last, next, strings.Join(j.Command, " "))
	}
}

// ErrBusy: another run of the job holds its lock.
var ErrBusy = errors.New("schedule: an earlier run of this job is still going")

// Run is one run of job name, the service's ExecStart. The command's own exit status does not
// fail the run; a letter that could not be delivered does, so the journal shows it.
func (s *Scheduler) Run(ctx context.Context, name string) error {
	j, err := s.Load(name)
	if err != nil {
		return err
	}
	unlock, ok, err := s.lockJob(name)
	if err != nil {
		return err
	}
	if !ok {
		return ErrBusy
	}
	defer unlock()
	st := s.state(name)
	now := s.now()
	if j.Until != "" {
		end, _ := time.ParseInLocation(DateLayout, j.Until, time.Local)
		if !now.Before(end.AddDate(0, 0, 1)) {
			return s.end(ctx, j, st)
		}
	}

	cmd := exec.CommandContext(ctx, j.Command[0], j.Command[1:]...)
	cmd.Dir = j.Cwd
	cmd.Env = append(os.Environ(), "HIVE_FRONT="+j.Front)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = s.Err
	code := 0
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			st.LastRun, st.LastExit, st.Mailed = now.Format(time.RFC3339), 127, false
			writeJSON(filepath.Join(s.jobDir(name), "state.json"), st)
			subject := fmt.Sprintf("schedule %s: the command did not start", name)
			if !s.Mail(ctx, j.Front, j.From, subject, err.Error()) {
				return fmt.Errorf("schedule: %s did not start (%v) and the letter was not delivered", name, err)
			}
			return fmt.Errorf("schedule: %s did not start: %v", name, err)
		}
		code = ee.ExitCode()
	}
	subject, body := Letter(out.String())
	mailIt := subject != "" || slices.Contains(j.MailExit, code)
	st.LastRun, st.LastExit, st.Mailed = now.Format(time.RFC3339), code, false
	if mailIt {
		if subject == "" {
			subject = fmt.Sprintf("schedule %s: exit %d", name, code)
		}
		if code != 0 {
			if body != "" {
				body += "\n\n"
			}
			body += fmt.Sprintf("(exit status %d)", code)
		}
		if !s.Mail(ctx, j.Front, j.From, subject, body) {
			writeJSON(filepath.Join(s.jobDir(name), "state.json"), st)
			return fmt.Errorf("schedule: %s found something but the letter was not delivered: %s", name, subject)
		}
		st.Mailed = true
		fmt.Fprintf(s.Out, "schedule: %s mailed: %s\n", name, subject)
	}
	return writeJSON(filepath.Join(s.jobDir(name), "state.json"), st)
}

// end sends the final letter of a job past its end date and disables its timer. Without a
// delivered letter the timer stays, so the next run tries again; a letter delivered but a timer
// that could not be disabled is not ended either: the next run disables it, without a second
// letter.
func (s *Scheduler) end(ctx context.Context, j *Job, st State) error {
	if st.Ended {
		return nil
	}
	stateFile := filepath.Join(s.jobDir(j.Name), "state.json")
	if !st.FinalMailed {
		last := "it never ran"
		if st.LastRun != "" {
			last = "its last run was " + st.LastRun + " (exit " + strconv.Itoa(st.LastExit) + ")"
		}
		subject := fmt.Sprintf("schedule %s: ended (until %s)", j.Name, j.Until)
		body := fmt.Sprintf("The watch %s passed its end date %s; %s. Its timer is disabled. Remove it: hive schedule rm %s", j.Name, j.Until, last, j.Name)
		if !s.Mail(ctx, j.Front, j.From, subject, body) {
			return fmt.Errorf("schedule: the final letter of %s was not delivered", j.Name)
		}
		st.FinalMailed = true
		if err := writeJSON(stateFile, st); err != nil {
			return fmt.Errorf("schedule: %s: final letter sent, but its state could not be saved: %v", j.Name, err)
		}
	}
	if _, err := s.systemctl(ctx, "disable", "--now", Unit(j.Name)+".timer"); err != nil {
		return fmt.Errorf("schedule: %s ended, but %s.timer could not be disabled (the next run tries again): %v", j.Name, Unit(j.Name), err)
	}
	st.Ended = true
	if err := writeJSON(stateFile, st); err != nil {
		return fmt.Errorf("schedule: %s: timer disabled, but its state could not be saved: %v", j.Name, err)
	}
	fmt.Fprintf(s.Out, "schedule: %s ended — final letter sent, timer disabled\n", j.Name)
	return nil
}

// Letter splits a run's stdout into the subject (its first non-blank line, trimmed) and the body
// (everything after that line, trimmed). Both are empty when the output is blank.
func Letter(out string) (subject, body string) {
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		if t := strings.TrimSpace(l); t != "" {
			return t, strings.TrimSpace(strings.Join(lines[i+1:], "\n"))
		}
	}
	return "", ""
}
