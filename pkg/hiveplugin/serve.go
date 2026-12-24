package hiveplugin

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

// Plugin is what a Go plugin implements for Serve. Manifest is required; every other field is
// used only when the manifest declares the matching capability.
type Plugin struct {
	Manifest Manifest
	// Command runs `hive <command> args…`: args are the plugin's argv after its name (git style).
	// It returns the exit status.
	Command func(ctx context.Context, args []string) int
	// CheckBrief answers a brief check.
	CheckBrief func(ctx context.Context, in BriefCheck) (BriefVerdict, error)
	// Handle answers an event.
	Handle func(ctx context.Context, ev Event) (EventReply, error)
	// RunJob runs a job; a non-nil error makes the run fail.
	RunJob func(ctx context.Context, job string) error
	// Text returns the plugin's text for a slot.
	Text func(ctx context.Context, in TextRequest) (string, error)
}

// Serve answers one invocation of the plugin and returns the exit status for os.Exit:
//
//	func main() { os.Exit(hiveplugin.Serve(p)) }
//
// The context it hands on ends on SIGTERM or SIGINT: hive sends SIGTERM when an op runs out of
// time.
func Serve(p Plugin) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return ServeArgs(ctx, p, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
}

// ServeArgs is Serve with its arguments and streams given, for tests.
func ServeArgs(ctx context.Context, p Plugin, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "hive-plugin" {
		if p.Command == nil {
			fmt.Fprintf(stderr, "hive-%s: a hive plugin — hive runs it\n", p.Manifest.Name)
			return 2
		}
		return p.Command(ctx, args)
	}
	if len(args) < 2 {
		fmt.Fprintln(stderr, "usage: hive-plugin <op>")
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "hive-%s: %s: %s\n", p.Manifest.Name, args[1], err)
		return 1
	}
	in, err := io.ReadAll(stdin)
	if err != nil {
		return fail(err)
	}
	reply := func(v any) int {
		b, err := json.Marshal(v)
		if err != nil {
			return fail(err)
		}
		stdout.Write(append(b, '\n'))
		return 0
	}
	switch args[1] {
	case OpManifest:
		m := p.Manifest
		m.Protocol = Protocol
		return reply(m)
	case OpBriefCheck:
		if p.CheckBrief == nil {
			return fail(errors.New("no brief gate"))
		}
		var req BriefCheck
		if err := json.Unmarshal(in, &req); err != nil {
			return fail(err)
		}
		v, err := p.CheckBrief(ctx, req)
		if err != nil {
			return fail(err)
		}
		return reply(v)
	case OpEvent:
		if p.Handle == nil {
			return fail(errors.New("no event handler"))
		}
		var req Event
		if err := json.Unmarshal(in, &req); err != nil {
			return fail(err)
		}
		v, err := p.Handle(ctx, req)
		if err != nil {
			return fail(err)
		}
		return reply(v)
	case OpJob:
		if p.RunJob == nil || len(args) < 3 {
			return fail(errors.New("no such job"))
		}
		if err := p.RunJob(ctx, args[2]); err != nil {
			return fail(err)
		}
		return 0
	case OpText:
		if p.Text == nil {
			return fail(errors.New("no text"))
		}
		var req TextRequest
		if len(bytes.TrimSpace(in)) > 0 {
			if err := json.Unmarshal(in, &req); err != nil {
				return fail(err)
			}
		}
		if req.Slot == "" && len(args) > 2 {
			req.Slot = args[2]
		}
		s, err := p.Text(ctx, req)
		if err != nil {
			return fail(err)
		}
		io.WriteString(stdout, s)
		return 0
	}
	return fail(errors.New("unknown op"))
}

// hiveBin is the hive binary a plugin calls back: HIVE_BIN, which hive sets for every op, else
// hive on PATH.
func hiveBin() string {
	if b := os.Getenv("HIVE_BIN"); b != "" {
		return b
	}
	return "hive"
}

// Program is the name of the program that runs the plugin, for the commands a plugin names in its
// texts: "hc-hive" or "hive".
func Program() string {
	if filepath.Base(hiveBin()) == "hc-hive" {
		return "hc-hive"
	}
	return "hive"
}

// Send mails to through `hive send`, as sender from, in front (empty: the default front, or
// HIVE_FRONT). It returns an error when the letter was not delivered to every target: a plugin
// advances its own markers only after a nil error.
func Send(ctx context.Context, from, front, to, subject, body string) error {
	args := []string{}
	if front != "" {
		args = append(args, "--front", front)
	}
	args = append(args, "send", to, subject, "--body", body)
	cmd := exec.CommandContext(ctx, hiveBin(), args...)
	cmd.Env = append(withoutKeys(os.Environ(), "HIVE_DRONE", "KIND"), "HIVE_DRONE="+from)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("hive send %s: %v: %s", to, err, strings.TrimSpace(errb.String()))
	}
	return nil
}

// State reads the swarm through `hive state --json`.
func State(ctx context.Context) (Swarm, error) {
	cmd := exec.CommandContext(ctx, hiveBin(), "state", "--json")
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		return Swarm{}, fmt.Errorf("hive state: %v: %s", err, strings.TrimSpace(errb.String()))
	}
	var s Swarm
	if err := json.Unmarshal(out, &s); err != nil {
		return Swarm{}, fmt.Errorf("hive state: %v", err)
	}
	return s, nil
}

func withoutKeys(env []string, keys ...string) []string {
	out := env[:0:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		drop := false
		for _, x := range keys {
			if k == x {
				drop = true
			}
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}
