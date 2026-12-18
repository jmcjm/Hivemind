package herdr

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Exec is the Client that runs the herdr CLI.
type Exec struct {
	// Bin is the program to run; "herdr" (looked up on PATH at each call) when empty.
	Bin string
}

var _ Client = Exec{}

// Error is a herdr call that failed: it could not start, or exited non-zero.
type Error struct {
	Args   []string // argv after the program name
	Output string   // stderr and stdout of the call, stderr first
	Code   string   // error.code from herdr's JSON error, when it printed one
	Err    error    // the exec error
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Output)
	if msg == "" {
		msg = e.Err.Error()
	}
	return fmt.Sprintf("herdr %s: %s", strings.Join(e.Args, " "), msg)
}

func (e *Error) Unwrap() error { return e.Err }

func (x Exec) bin() string {
	if x.Bin != "" {
		return x.Bin
	}
	return "herdr"
}

// run executes herdr with args and returns its stdout.
func (x Exec) run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, x.bin(), args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		out := stderr.String() + stdout.String()
		return nil, &Error{Args: args, Output: out, Code: errorCode(stderr.Bytes(), stdout.Bytes()), Err: err}
	}
	return stdout.Bytes(), nil
}

// call runs herdr and decodes the reply's payload into out (nil: the reply is not read).
func (x Exec) call(ctx context.Context, out any, args ...string) error {
	b, err := x.run(ctx, args...)
	if err != nil || out == nil {
		return err
	}
	if err := json.Unmarshal(payload(b), out); err != nil {
		return &Error{Args: args, Output: string(b), Err: fmt.Errorf("unreadable reply: %w", err)}
	}
	return nil
}

// payload returns the "result" member of a reply object, or the reply itself.
func payload(b []byte) []byte {
	var top map[string]jsontext.Value
	if json.Unmarshal(b, &top) == nil {
		if r, ok := top["result"]; ok {
			return r
		}
	}
	return b
}

// errorCode finds {"error":{"code":"…"}} in the first of the outputs that holds one.
func errorCode(outs ...[]byte) string {
	for _, o := range outs {
		var e struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(bytes.TrimSpace(o), &e) == nil && e.Error.Code != "" {
			return e.Error.Code
		}
	}
	return ""
}

func contains(s, sub string) bool { return sub != "" && strings.Contains(s, sub) }

func ms(d time.Duration) string { return strconv.FormatInt(d.Milliseconds(), 10) }

func (x Exec) WorkspaceList(ctx context.Context) error {
	_, err := x.run(ctx, "workspace", "list")
	return err
}

func (x Exec) Reachable(ctx context.Context) bool { return x.WorkspaceList(ctx) == nil }

func (x Exec) PaneGet(ctx context.Context, pane string) (Pane, error) {
	var r struct {
		Pane *Pane `json:"pane"`
	}
	b, err := x.run(ctx, "pane", "get", pane)
	if err != nil {
		return Pane{}, err
	}
	pl := payload(b)
	if err := json.Unmarshal(pl, &r); err != nil {
		return Pane{}, &Error{Args: []string{"pane", "get", pane}, Output: string(b), Err: fmt.Errorf("unreadable reply: %w", err)}
	}
	if r.Pane != nil {
		return *r.Pane, nil
	}
	// No "pane" member: the payload is the pane itself, as bash pane_status read it.
	var p Pane
	if err := json.Unmarshal(pl, &p); err != nil {
		return Pane{}, &Error{Args: []string{"pane", "get", pane}, Output: string(b), Err: fmt.Errorf("unreadable reply: %w", err)}
	}
	return p, nil
}

func (x Exec) PaneCurrent(ctx context.Context) (string, error) {
	var r struct {
		Pane Pane `json:"pane"`
	}
	if err := x.call(ctx, &r, "pane", "current", "--current"); err != nil {
		return "", err
	}
	if r.Pane.PaneID == "" {
		return "", &Error{Args: []string{"pane", "current", "--current"}, Err: fmt.Errorf("no pane id in the reply")}
	}
	return r.Pane.PaneID, nil
}

func (x Exec) PaneRead(ctx context.Context, pane string, o ReadOpts) (string, error) {
	args := []string{"pane", "read", pane, "--source", "visible"}
	if o.Lines > 0 {
		args = append(args, "--lines", strconv.Itoa(o.Lines))
	}
	if o.ANSI {
		args = append(args, "--format", "ansi")
	}
	b, err := x.run(ctx, args...)
	return string(b), err
}

func (x Exec) PaneSendKeys(ctx context.Context, pane string, keys ...string) error {
	return x.call(ctx, nil, append([]string{"pane", "send-keys", pane}, keys...)...)
}

func (x Exec) PaneSendText(ctx context.Context, pane, text string) error {
	return x.call(ctx, nil, "pane", "send-text", pane, text)
}

func (x Exec) PaneClose(ctx context.Context, pane string) error {
	return x.call(ctx, nil, "pane", "close", pane)
}

func createArgs(o CreateOpts) []string {
	a := []string{"--label", o.Label, "--cwd", o.Cwd, "--no-focus"}
	for _, e := range o.Env {
		a = append(a, "--env", e)
	}
	return a
}

type createReply struct {
	Workspace struct {
		WorkspaceID string `json:"workspace_id"`
	} `json:"workspace"`
	Tab struct {
		TabID string `json:"tab_id"`
	} `json:"tab"`
	RootPane struct {
		PaneID string `json:"pane_id"`
	} `json:"root_pane"`
}

func (x Exec) WorkspaceCreate(ctx context.Context, o CreateOpts) (Created, error) {
	var r createReply
	args := append([]string{"workspace", "create"}, createArgs(o)...)
	if err := x.call(ctx, &r, args...); err != nil {
		return Created{}, err
	}
	c := Created{WorkspaceID: r.Workspace.WorkspaceID, PaneID: r.RootPane.PaneID}
	if c.WorkspaceID == "" || c.PaneID == "" {
		return c, &Error{Args: args, Err: fmt.Errorf("workspace create returned an incomplete response")}
	}
	return c, nil
}

func (x Exec) TabCreate(ctx context.Context, workspace string, o CreateOpts) (Created, error) {
	var r createReply
	args := append([]string{"tab", "create", "--workspace", workspace}, createArgs(o)...)
	if err := x.call(ctx, &r, args...); err != nil {
		return Created{}, err
	}
	c := Created{WorkspaceID: workspace, TabID: r.Tab.TabID, PaneID: r.RootPane.PaneID}
	if c.TabID == "" || c.PaneID == "" {
		return c, &Error{Args: args, Err: fmt.Errorf("tab create returned an incomplete response")}
	}
	return c, nil
}

func (x Exec) WorkspaceGet(ctx context.Context, workspace string) (Workspace, error) {
	var r struct {
		Workspace Workspace `json:"workspace"`
	}
	err := x.call(ctx, &r, "workspace", "get", workspace)
	return r.Workspace, err
}

func (x Exec) WorkspaceClose(ctx context.Context, workspace string) error {
	return x.call(ctx, nil, "workspace", "close", workspace)
}

func (x Exec) WorkspaceRename(ctx context.Context, workspace, label string) error {
	return x.call(ctx, nil, "workspace", "rename", workspace, label)
}

func (x Exec) TabGet(ctx context.Context, tab string) (Tab, error) {
	var r struct {
		Tab Tab `json:"tab"`
	}
	err := x.call(ctx, &r, "tab", "get", tab)
	return r.Tab, err
}

func (x Exec) TabClose(ctx context.Context, tab string) error {
	return x.call(ctx, nil, "tab", "close", tab)
}

func (x Exec) TabRename(ctx context.Context, tab, label string) error {
	return x.call(ctx, nil, "tab", "rename", tab, label)
}

func (x Exec) AgentStart(ctx context.Context, name, kind, pane string, timeout time.Duration, argv []string) error {
	args := append([]string{"agent", "start", name, "--kind", kind, "--pane", pane, "--timeout", ms(timeout), "--"}, argv...)
	return x.call(ctx, nil, args...)
}

func (x Exec) AgentPrompt(ctx context.Context, target, text string) error {
	return x.call(ctx, nil, "agent", "prompt", target, text)
}

func (x Exec) AgentSendKeys(ctx context.Context, name string, keys ...string) error {
	return x.call(ctx, nil, append([]string{"agent", "send-keys", name}, keys...)...)
}

func (x Exec) AgentWait(ctx context.Context, name string, until []string, timeout time.Duration) error {
	args := []string{"agent", "wait", name}
	for _, u := range until {
		args = append(args, "--until", u)
	}
	return x.call(ctx, nil, append(args, "--timeout", ms(timeout))...)
}

func (x Exec) AgentRename(ctx context.Context, pane, name string) error {
	return x.call(ctx, nil, "agent", "rename", pane, name)
}

func (x Exec) NotificationShow(ctx context.Context, title, body, sound string) (bool, error) {
	var r struct {
		Shown bool `json:"shown"`
	}
	args := []string{"notification", "show", title, "--body", body}
	if sound != "" {
		args = append(args, "--sound", sound)
	}
	err := x.call(ctx, &r, args...)
	return r.Shown, err
}
