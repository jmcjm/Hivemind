// Package herdr talks to the herdr terminal workspace manager through its CLI.
//
// Every call execs the `herdr` found on PATH with the argv the bash version used, so the fake
// herdr of the test suites records the same lines. Replies are JSON on stdout; the payload is
// the "result" member when there is one, else the whole object. A failed call returns *Error,
// whose Code is herdr's error code ("agent_blocked", "agent_pane_busy", "agent_not_ready", …)
// when herdr printed one.
package herdr

import (
	"context"
	"errors"
	"time"
)

// Client is herdr. Method names follow the CLI calls (`herdr pane get` → PaneGet).
type Client interface {
	// WorkspaceList runs `herdr workspace list`. Only its success matters: see Reachable.
	WorkspaceList(ctx context.Context) error
	// Reachable reports whether the herdr server is up and speaks this client's protocol: a
	// real round trip (`workspace list`), because `herdr status server` exits 0 with no server
	// and a server from before a client update rejects every call with protocol_mismatch.
	Reachable(ctx context.Context) bool

	PaneGet(ctx context.Context, pane string) (Pane, error)
	PaneCurrent(ctx context.Context) (string, error)
	PaneRead(ctx context.Context, pane string, o ReadOpts) (string, error)
	PaneSendKeys(ctx context.Context, pane string, keys ...string) error
	PaneSendText(ctx context.Context, pane, text string) error
	PaneClose(ctx context.Context, pane string) error

	WorkspaceCreate(ctx context.Context, o CreateOpts) (Created, error)
	WorkspaceGet(ctx context.Context, workspace string) (Workspace, error)
	WorkspaceClose(ctx context.Context, workspace string) error
	WorkspaceRename(ctx context.Context, workspace, label string) error

	TabCreate(ctx context.Context, workspace string, o CreateOpts) (Created, error)
	TabGet(ctx context.Context, tab string) (Tab, error)
	TabClose(ctx context.Context, tab string) error
	TabRename(ctx context.Context, tab, label string) error

	AgentStart(ctx context.Context, name, kind, pane string, timeout time.Duration, argv []string) error
	AgentPrompt(ctx context.Context, target, text string) error
	AgentSendKeys(ctx context.Context, name string, keys ...string) error
	AgentWait(ctx context.Context, name string, until []string, timeout time.Duration) error
	AgentRename(ctx context.Context, pane, name string) error

	NotificationShow(ctx context.Context, title, body, sound string) (shown bool, err error)
}

// Pane is the "pane" object of `herdr pane get`.
type Pane struct {
	PaneID        string        `json:"pane_id"`
	WorkspaceID   string        `json:"workspace_id"`
	TabID         string        `json:"tab_id"`
	Agent         string        `json:"agent"`
	AgentStatus   string        `json:"agent_status"` // idle | working | blocked | done | unknown
	Cwd           string        `json:"cwd"`
	ForegroundCwd string        `json:"foreground_cwd"`
	AgentSession  *AgentSession `json:"agent_session"`
}

// AgentSession is the agent session herdr tracks for a pane.
type AgentSession struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// Workspace is the "workspace" object of `herdr workspace get`.
type Workspace struct {
	WorkspaceID string `json:"workspace_id"`
	PaneCount   int    `json:"pane_count"`
	TabCount    int    `json:"tab_count"`
}

// Tab is the "tab" object of `herdr tab get`.
type Tab struct {
	TabID     string `json:"tab_id"`
	PaneCount int    `json:"pane_count"`
}

// Created is what `workspace create` and `tab create` report. TabID is empty for a workspace,
// WorkspaceID is empty for a tab.
type Created struct {
	WorkspaceID string
	TabID       string
	PaneID      string // root pane
}

// CreateOpts are the flags of `workspace create` / `tab create`. Both always pass --no-focus.
type CreateOpts struct {
	Label string
	Cwd   string
	Env   []string // KEY=VALUE, one --env each, in order
}

// ReadOpts are the flags of `pane read`. The source is always "visible".
type ReadOpts struct {
	Lines int  // --lines N; 0 leaves the flag out
	ANSI  bool // --format ansi
}

// Status is a pane's agent status as the bash pane_status reported it, with one difference:
// "dead" only when herdr answers that the pane does not exist (pane_not_found). Any other failure
// (no server, a dropped connection, an unreadable reply) proves nothing about the pane and gives
// "unknown", as a pane without a reported status does: callers that remove a dead drone's state
// must never do it on a lookup that merely failed.
func Status(ctx context.Context, c Client, pane string) string {
	p, err := c.PaneGet(ctx, pane)
	if err != nil {
		if HasCode(err, "pane_not_found") {
			return "dead"
		}
		return "unknown"
	}
	if p.AgentStatus == "" {
		return "unknown"
	}
	return p.AgentStatus
}

// HasCode reports whether err is a herdr error carrying code, either as the parsed error code or
// anywhere in herdr's output (the bash version matched the output text).
func HasCode(err error, code string) bool {
	var e *Error
	if !errors.As(err, &e) {
		return false
	}
	return e.Code == code || contains(e.Output, code)
}
