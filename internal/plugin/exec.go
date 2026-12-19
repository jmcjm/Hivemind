package plugin

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Exec is an external plugin: the executable hive-<name>, spoken to through exec protocol v1.
// It implements every capability interface; the registry calls one only when the manifest
// declares the capability.
type Exec struct {
	name     string
	path     string
	manifest Manifest
	// env is what every run of the plugin gets on top of hive's own environment.
	env []string
}

// Name is the plugin's name.
func (x *Exec) Name() string { return x.name }

// Path is the executable.
func (x *Exec) Path() string { return x.path }

// Manifest is what the plugin declared.
func (x *Exec) Manifest() Manifest { return x.manifest }

// gracePeriod is how long a plugin has to end after SIGTERM before it is killed.
const gracePeriod = 2 * time.Second

// OpError is an op that did not give a valid reply.
type OpError struct {
	Plugin, Op string
	Err        error
	Stderr     string // its first line
	TimedOut   bool
}

func (e *OpError) Error() string {
	s := e.Plugin + " " + e.Op + ": "
	switch {
	case e.TimedOut:
		s += "no answer in time"
	case e.Err != nil:
		s += e.Err.Error()
	}
	if e.Stderr != "" {
		s += " (" + e.Stderr + ")"
	}
	return s
}

// command prepares hive-<name> args… in a process group of its own, so a timeout ends the
// plugin's children too.
func command(ctx context.Context, path string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = gracePeriod
	return cmd
}

// processEnv is hive's environment with the plugin's variables set.
func processEnv(extra []string) []string {
	keys := map[string]bool{}
	for _, kv := range extra {
		k, _, _ := strings.Cut(kv, "=")
		keys[k] = true
	}
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !keys[k] {
			out = append(out, kv)
		}
	}
	return append(out, extra...)
}

// call runs `hive-<name> hive-plugin <op> [arg]` with req as JSON on stdin and returns stdout.
func (x *Exec) call(ctx context.Context, timeout time.Duration, op, arg string, req any) ([]byte, error) {
	in := []byte("{}")
	if req != nil {
		b, err := json.Marshal(req, json.Deterministic(true))
		if err != nil {
			return nil, &OpError{Plugin: x.name, Op: op, Err: err}
		}
		in = b
	}
	return runOp(ctx, x.path, x.name, timeout, x.env, op, arg, in)
}

func runOp(ctx context.Context, path, name string, timeout time.Duration, env []string, op, arg string, in []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := []string{"hive-plugin", op}
	if arg != "" {
		args = append(args, arg)
	}
	cmd := command(ctx, path, processEnv(env), args...)
	cmd.Stdin = bytes.NewReader(in)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil {
		first, _, _ := strings.Cut(strings.TrimSpace(errb.String()), "\n")
		oe := &OpError{Plugin: name, Op: op, Err: err, Stderr: first}
		if ctx.Err() != nil {
			oe.TimedOut = true
		}
		return nil, oe
	}
	return out.Bytes(), nil
}

// decode reads one JSON object reply; an empty reply is the empty object.
func decode(name, op string, out []byte, v any) error {
	if len(bytes.TrimSpace(out)) == 0 {
		out = []byte("{}")
	}
	if err := json.Unmarshal(out, v); err != nil {
		return &OpError{Plugin: name, Op: op, Err: fmt.Errorf("unreadable reply: %v", err)}
	}
	return nil
}

// readManifest asks the executable at path for its manifest.
func readManifest(ctx context.Context, name, path string, env []string) (Manifest, error) {
	out, err := runOp(ctx, path, name, opTimeout, env, hiveplugin.OpManifest, "", []byte(`{"protocol":1}`))
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := decode(name, hiveplugin.OpManifest, out, &m); err != nil {
		return Manifest{}, err
	}
	if m.Protocol != hiveplugin.Protocol {
		return Manifest{}, fmt.Errorf("%s speaks plugin protocol %d, this hive speaks %d", name, m.Protocol, hiveplugin.Protocol)
	}
	if m.Name != name {
		return Manifest{}, fmt.Errorf("%s names itself %q in its manifest", path, m.Name)
	}
	return m, nil
}

// CheckBrief runs the brief-check op.
func (x *Exec) CheckBrief(ctx context.Context, _ Host, in BriefIn) (BriefOut, error) {
	out, err := x.call(ctx, timeoutOf(x.manifest.Timeouts.Gate, gateTimeout, gateTimeout), hiveplugin.OpBriefCheck, "", in)
	if err != nil {
		return BriefOut{}, err
	}
	var v BriefOut
	if err := decode(x.name, hiveplugin.OpBriefCheck, out, &v); err != nil {
		return BriefOut{}, err
	}
	return v, nil
}

// Handle runs the event op.
func (x *Exec) Handle(ctx context.Context, _ Host, ev Event) (EventOut, error) {
	out, err := x.call(ctx, timeoutOf(x.manifest.Timeouts.Event, eventTimeout, eventCap), hiveplugin.OpEvent, "", ev)
	if err != nil {
		return EventOut{}, err
	}
	var v EventOut
	if err := decode(x.name, hiveplugin.OpEvent, out, &v); err != nil {
		return EventOut{}, err
	}
	return v, nil
}

// Text runs the text op; the reply is raw text.
func (x *Exec) Text(ctx context.Context, _ Host, tc TextCtx) (string, error) {
	out, err := x.call(ctx, timeoutOf(x.manifest.Timeouts.Text, textTimeout, textCap), hiveplugin.OpText, tc.Slot, tc)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// RunJob runs the job op with the job's output going where hive's goes (the journal, under
// systemd). Its exit status is the job's result. The caller bounds ctx by the job's timeout.
func (x *Exec) RunJob(ctx context.Context, _ Host, job string) error {
	return x.runJob(ctx, job, os.Stdout, os.Stderr)
}

func (x *Exec) runJob(ctx context.Context, job string, stdout, stderr io.Writer) error {
	b, _ := json.Marshal(hiveplugin.JobRequest{Protocol: hiveplugin.Protocol, Job: job})
	cmd := command(ctx, x.path, processEnv(append(x.env, "HIVE_JOB="+job)), "hive-plugin", hiveplugin.OpJob, job)
	cmd.Stdin = bytes.NewReader(b)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	return cmd.Run()
}

// Commands are the plugin's commands: each runs the executable with the arguments as typed,
// stdio passed through, and exits with its status. Tab completion is forwarded as cobra's
// __complete request.
func (x *Exec) Commands(Host) []*cobra.Command {
	var out []*cobra.Command
	for _, name := range x.manifest.CommandNames() {
		out = append(out, PassThrough(name, x.path, x.name, x.env, "plugin "+x.name))
	}
	return out
}

// ExitCode is a command's exit status for the process.
type ExitCode int

func (e ExitCode) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// PassThrough is the command `hive <name> args…` that runs path: with args as they are when name
// is the plugin's own name, with name in front of them otherwise.
func PassThrough(name, path, plugin string, env []string, short string) *cobra.Command {
	argv := func(args []string) []string {
		if name == plugin {
			return args
		}
		return append([]string{name}, args...)
	}
	return &cobra.Command{
		Use:                name,
		Short:              short,
		DisableFlagParsing: true,
		Annotations:        map[string]string{"hive/plugin": plugin},
		RunE: func(cmd *cobra.Command, args []string) error {
			c := exec.Command(path, argv(args)...)
			c.Env = processEnv(env)
			c.Stdin, c.Stdout, c.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
			err := c.Run()
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				return ExitCode(ee.ExitCode())
			}
			return err
		},
		ValidArgsFunction: func(_ *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
			ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
			defer cancel()
			c := command(ctx, path, processEnv(env), append([]string{cobra.ShellCompNoDescRequestCmd}, append(argv(args), toComplete)...)...)
			out, err := c.Output()
			if err != nil {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			var words []cobra.Completion
			dir := cobra.ShellCompDirectiveNoFileComp
			for _, l := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
				if strings.HasPrefix(l, ":") {
					var d int
					if _, err := fmt.Sscanf(l, ":%d", &d); err == nil {
						dir = cobra.ShellCompDirective(d)
					}
					break
				}
				if l != "" {
					words = append(words, l)
				}
			}
			return words, dir
		},
	}
}
