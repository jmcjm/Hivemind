package plugin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// JobError is a job run that did not succeed; Code is the exit status hive plugin run ends with.
type JobError struct {
	Code int
	Msg  string
}

func (e *JobError) Error() string { return e.Msg }

// ErrJobBusy: the job's previous run still holds its lock.
var ErrJobBusy = errors.New("already running")

// JobLock is the lock one run of a job holds: $HIVE_DIR/<plugin>/.job-<job>.lock.
func JobLock(hiveDir, plugin, job string) string {
	return filepath.Join(hiveDir, plugin, ".job-"+job+".lock")
}

// RunJob runs job of the enabled plugin name: one run at a time (a run that finds the lock held
// returns ErrJobBusy at once), ended after the job's timeout. A job that fails or runs out of
// time returns a *JobError: exit 124 for the timeout, the job's own status otherwise.
func (r *Registry) RunJob(ctx context.Context, name, job string) error {
	p, ok := r.Get(name)
	if !ok {
		for _, pr := range r.Problems() {
			if pr.Name == name {
				return &JobError{Code: 1, Msg: pr.Error()}
			}
		}
		return &JobError{Code: 1, Msg: fmt.Sprintf("plugin %s is not enabled (HIVE_PLUGINS)", name)}
	}
	m := p.Manifest()
	j, ok := m.Job(job)
	jr, isRunner := p.(JobRunner)
	if !ok || !m.Has(hiveplugin.CapJob) || !isRunner {
		return &JobError{Code: 1, Msg: fmt.Sprintf("plugin %s has no job %s", name, job)}
	}
	dir := filepath.Join(r.cfg.Dir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return &JobError{Code: 1, Msg: err.Error()}
	}
	unlock, free, err := lock.TryFlock(JobLock(r.cfg.Dir, name, job))
	if err != nil {
		return &JobError{Code: 1, Msg: err.Error()}
	}
	if !free {
		return ErrJobBusy
	}
	defer unlock()
	limit := timeoutOf(j.Timeout, jobTimeout, 24*time.Hour)
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	err = jr.RunJob(ctx, r.host, job)
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return &JobError{Code: 124, Msg: fmt.Sprintf("plugin run: %s %s ran out of its %s and was stopped", name, job, limit)}
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() > 0 {
		return &JobError{Code: ee.ExitCode(), Msg: fmt.Sprintf("plugin run: %s %s failed (exit %d)", name, job, ee.ExitCode())}
	}
	return &JobError{Code: 1, Msg: fmt.Sprintf("plugin run: %s %s failed: %v", name, job, err)}
}

// Unit is one systemd unit file.
type Unit struct {
	Name    string // <prefix><plugin>-<job>.service or .timer
	Content string
}

// UnitStyle is how a program names and fills the units of its plugin jobs.
type UnitStyle struct {
	Prefix string // of the unit names: hive-, hc-hive-
	Mark   string // starts the first line, before "<plugin> <job>": the units are found again by it
	Exe    string // the program as the units name it (%h/… under the home directory)
	Env    string // its Environment= lines
}

// UnitPrefix is the Mark of today's hive's units.
const UnitPrefix = "# hive plugin job "

// CalendarKey is the setting that overrides a job's calendar: HIVE_JOB_<PLUGIN>_<JOB>_CALENDAR,
// upper case, '-' as '_'.
func CalendarKey(plugin, job string) string {
	up := func(s string) string { return strings.ToUpper(strings.ReplaceAll(s, "-", "_")) }
	return "HIVE_JOB_" + up(plugin) + "_" + up(job) + "_CALENDAR"
}

// JobUnits renders a .service and a .timer for every job of every enabled plugin.
func (r *Registry) JobUnits(st UnitStyle) []Unit {
	var out []Unit
	for _, p := range r.Plugins() {
		m := p.Manifest()
		if _, ok := p.(JobRunner); !ok || !m.Has(hiveplugin.CapJob) {
			continue
		}
		jobs := append([]hiveplugin.Job(nil), m.Jobs...)
		sort.SliceStable(jobs, func(a, b int) bool { return jobs[a].Name < jobs[b].Name })
		for _, j := range jobs {
			if !validName(j.Name) {
				continue
			}
			cal := j.Calendar
			if v := r.cfg.String(CalendarKey(p.Name(), j.Name), ""); v != "" {
				cal = nil
				for _, c := range strings.Split(v, ";") {
					if c = strings.TrimSpace(c); c != "" {
						cal = append(cal, c)
					}
				}
			}
			if len(cal) == 0 {
				continue
			}
			unit := st.Prefix + p.Name() + "-" + j.Name
			head := st.Mark + p.Name() + " " + j.Name + "\n"
			svc := head + "[Unit]\nDescription=hive plugin " + p.Name() + ": job " + j.Name + "\n\n" +
				"[Service]\nType=oneshot\n" + st.Env +
				"ExecStart=" + st.Exe + " plugin run " + p.Name() + " " + j.Name + "\n"
			tmr := head + "[Unit]\nDescription=hive plugin " + p.Name() + ": job " + j.Name + " on its calendar\n\n[Timer]\n"
			for _, c := range cal {
				tmr += "OnCalendar=" + c + "\n"
			}
			tmr += "AccuracySec=1min\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n"
			out = append(out, Unit{Name: unit + ".service", Content: svc}, Unit{Name: unit + ".timer", Content: tmr})
		}
	}
	return out
}
