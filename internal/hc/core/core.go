// Package core is a small client of herdr-core (hc): JSON-RPC 2.0 in plain mode, one request per
// connection, over the core's Unix socket.
//
// It offers only what hc-hive needs: start a terminal, read its facts, list, label and kill
// terminals, follow their events, and the core's identity. It has no way to type into a terminal (terminal.send,
// terminal.keys) on purpose: hc-hive never writes into a prompt.
package core

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Client talks to one core.
type Client struct {
	// Socket is the core's socket path; empty means Locate().
	Socket string
	// HC is the hc binary started to bring a stopped core up ("hc" from PATH when empty).
	HC string
}

// Locate finds the core's socket the way hc does: HC_SOCKET, else HC_TERMINAL_SOCKET (set in
// every terminal of a core), else $XDG_RUNTIME_DIR/herdr-core/<HC_SESSION or default>.sock.
func Locate(getenv func(string) string) string {
	for _, k := range []string{"HC_SOCKET", "HC_TERMINAL_SOCKET"} {
		if s := getenv(k); s != "" {
			return s
		}
	}
	rt := getenv("XDG_RUNTIME_DIR")
	if rt == "" {
		rt = filepath.Join(os.TempDir(), fmt.Sprintf("herdr-core-%d", os.Getuid()))
	}
	session := getenv("HC_SESSION")
	if session == "" {
		session = "default"
	}
	return filepath.Join(rt, "herdr-core", session+".sock")
}

// RPCError is an error the core answered with.
type RPCError struct {
	Code    int            `json:"code"`
	Message string         `json:"message"`
	Data    jsontext.Value `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if len(e.Data) > 0 {
		return fmt.Sprintf("hc: %s %s", e.Message, string(e.Data))
	}
	return "hc: " + e.Message
}

// NotFound reports whether err is the core's word that there is no such terminal, not a failure to
// answer.
func NotFound(err error) bool { return Kind(err) == "not_found" }

// Kind is the kind of error the core answered with (not_found, name_taken, unavailable …), "" when
// err is no answer of the core's.
func Kind(err error) string {
	var re *RPCError
	var data struct {
		Kind string `json:"kind"`
	}
	if !errors.As(err, &re) || json.Unmarshal(re.Data, &data, json.RejectUnknownMembers(false)) != nil {
		return ""
	}
	return data.Kind
}

// ErrNoCore is a core that is not running and could not be started.
var ErrNoCore = errors.New("hc: no core is running")

func (c *Client) socket() string {
	if c.Socket != "" {
		return c.Socket
	}
	return Locate(os.Getenv)
}

// Call sends one request and decodes its result into out (nil to ignore it).
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.socket())
	if err != nil {
		return fmt.Errorf("%w (%s): %v", ErrNoCore, c.socket(), err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	req, err := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params"`
	}{"2.0", 1, method, params})
	if err != nil {
		return err
	}
	if _, err := conn.Write(append(req, '\n')); err != nil {
		return err
	}
	line, err := bufio.NewReaderSize(conn, 1<<16).ReadBytes('\n')
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fmt.Errorf("hc: %s: no answer: %w", method, err)
	}
	var resp struct {
		Result jsontext.Value `json:"result"`
		Error  *RPCError      `json:"error"`
	}
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("hc: %s: unreadable answer: %v", method, err)
	}
	if resp.Error != nil {
		return resp.Error
	}
	if out == nil || len(resp.Result) == 0 {
		return nil
	}
	return json.Unmarshal(resp.Result, out, json.RejectUnknownMembers(false))
}

// Up makes sure a core answers, starting one with `hc server start` when none does. The started
// core inherits this process's environment, HC_SESSION and XDG_RUNTIME_DIR included, but not
// CLAUDE_CONFIG_DIR: every terminal gets the core's environment under its own, and a caller's
// Claude account would become the account of every terminal that names none.
func (c *Client) Up(ctx context.Context) (Status, error) {
	st, err := c.Status(ctx)
	if err == nil || !errors.Is(err, ErrNoCore) {
		return st, err
	}
	hc := c.HC
	if hc == "" {
		hc = "hc"
	}
	cmd := exec.CommandContext(ctx, hc, "server", "start")
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return Status{}, fmt.Errorf("%w: hc server start: %v %s", ErrNoCore, err, out)
	}
	for i := 0; i < 50; i++ {
		if st, err = c.Status(ctx); err == nil {
			return st, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return Status{}, err
}

// CoreInfo names a core.
type CoreInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Status is server.status.
type Status struct {
	Core    CoreInfo `json:"core"`
	Version string   `json:"version"`
	PID     int      `json:"pid"`
	Live    int      `json:"live"`
}

// Status asks the core who it is.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var st Status
	err := c.Call(ctx, "server.status", struct{}{}, &st)
	return st, err
}

// AgentStatus is what a program reports about itself (OSC 7501): app, state (idle, working,
// blocked, done …), and in its own words what it is at (Msg): the question it asks, the step it runs.
type AgentStatus struct {
	App   string `json:"app"`
	State string `json:"state"`
	Msg   string `json:"msg"`
}

// Terminal is the part of a terminal's facts hc-hive reads.
type Terminal struct {
	Address    string            `json:"address"`
	Name       string            `json:"name"`
	Argv       []string          `json:"argv"`
	Cwd        string            `json:"cwd"`
	Parent     string            `json:"parent"`
	Labels     map[string]string `json:"labels"`
	State      string            `json:"state"`
	Status     *AgentStatus      `json:"status"`
	StatusMS   *uint64           `json:"status_ms"` // when Status.State began (unix ms); a new Msg does not move it
	CreatedMS  *uint64           `json:"created_ms"`
	Turn       int               `json:"turn"`
	PID        *int              `json:"pid"`
	ExitCode   *int              `json:"exit_code"`
	Signal     *int              `json:"signal"`
	FinishedMS *uint64           `json:"finished_ms"`
	// Foreground is the program at the terminal's front. Argv is what the terminal was started
	// with last: after a core restart that is the shell a kept terminal comes back as, and the
	// resumed program runs as its foreground.
	Foreground *Foreground `json:"foreground"`
	// Reason is why the program ended (exited, killed, holder_lost …), or "signaled" while a
	// kept terminal waits for its new program.
	Reason string `json:"reason"`
}

// Foreground is the program a terminal's keys go to.
type Foreground struct {
	Argv []string `json:"argv"`
	Name string   `json:"name"`
	PID  int      `json:"pid"`
}

// Live reports whether the terminal's program still runs.
func (t Terminal) Live() bool { return t.State == "live" }

// Local reports whether the terminal runs on this core. terminal.list also has those of the
// machines connected to it (hc machine add), at machine/t7.
func (t Terminal) Local() bool { return !strings.Contains(t.Address, "/") }

// Run is terminal.run as hc-hive uses it: a program with its environment, labels and place in
// the tree, started without waiting.
type Run struct {
	Argv          []string          `json:"argv"`
	Cwd           string            `json:"cwd,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
	Name          string            `json:"name,omitempty"`
	Parent        string            `json:"parent,omitempty"`
	NoParent      bool              `json:"no_parent,omitempty"`
	OutliveParent bool              `json:"outlive_parent,omitempty"`
	NoNotify      bool              `json:"no_notify,omitempty"`
	Keep          bool              `json:"keep,omitempty"`
	// Caller is the terminal that starts this one. Of the terminals here only the caller can be the
	// parent of one on another machine: there Parent names a terminal of that machine.
	Caller string `json:"caller,omitempty"`
	// On is the machine to run on ("" here), one of Machines.
	On string `json:"on,omitempty"`
}

// Start runs r and returns the new terminal.
func (c *Client) Start(ctx context.Context, r Run) (Terminal, error) {
	var t Terminal
	err := c.Call(ctx, "terminal.run", struct {
		Run
		Wait bool `json:"wait"`
	}{r, false}, &t)
	return t, err
}

// Get reads one terminal, live or finished.
func (c *Client) Get(ctx context.Context, terminal string) (Terminal, error) {
	var t Terminal
	err := c.Call(ctx, "terminal.get", map[string]string{"terminal": terminal}, &t)
	return t, err
}

// List returns the terminals carrying all of labels (finished ones too with all).
func (c *Client) List(ctx context.Context, labels map[string]string, all bool) ([]Terminal, error) {
	var r struct {
		Terminals []Terminal `json:"terminals"`
	}
	err := c.Call(ctx, "terminal.list", struct {
		Labels map[string]string `json:"labels,omitempty"`
		All    bool              `json:"all"`
	}{labels, all}, &r)
	return r.Terminals, err
}

// Machine is another machine added to this core (hc machine add), and its line now.
type Machine struct {
	// ID is that machine's core's, and stays; Name is what this core calls it, the first part of its
	// terminals' addresses (name/t7), and can change.
	ID      string `json:"id"`
	Name    string `json:"name"`
	State   string `json:"state"` // connecting, connected, needs_login, unreachable
	Version string `json:"version"`
	// KeepsRunning is whether its terminals outlive a logout there; nil when unknown.
	KeepsRunning *bool  `json:"keeps_running_after_logout"`
	LingerUser   string `json:"logout_linger_user"`
}

// Connected reports whether the machine answers, as far as the core knows.
func (m Machine) Connected() bool { return m.State == "connected" }

// Machines lists the machines added to this core.
func (c *Client) Machines(ctx context.Context) ([]Machine, error) {
	var r struct {
		Machines []Machine `json:"machines"`
	}
	err := c.Call(ctx, "machine.list", struct{}{}, &r)
	return r.Machines, err
}

// ExecResult is what a program run by Exec wrote, and how it ended.
type ExecResult struct {
	Code      *int   `json:"code"` // nil when a signal ended it
	Stdout    []byte `json:"stdout"`
	Stderr    []byte `json:"stderr"`
	Truncated bool   `json:"truncated"`
	TimedOut  bool   `json:"timed_out"`
}

// ExecInputLimit is how much the core takes as a program's stdin.
const ExecInputLimit = 8 << 20

// Exec runs a line of sh on machine on, without a terminal, with input as its stdin. It ends when
// ctx does, on the machine too. A nonzero exit is a result, not an error.
func (c *Client) Exec(ctx context.Context, on, line string, input []byte) (ExecResult, error) {
	p := struct {
		On      string  `json:"on"`
		Line    string  `json:"line"`
		Input   []byte  `json:"input"`
		Timeout float64 `json:"timeout,omitempty"`
	}{On: on, Line: line, Input: input}
	if dl, ok := ctx.Deadline(); ok {
		p.Timeout = max(1, time.Until(dl).Seconds())
	}
	var r ExecResult
	err := c.Call(ctx, "machine.exec", p, &r)
	return r, err
}

// Kill ends a terminal's program and returns what was observed.
func (c *Client) Kill(ctx context.Context, terminal string) (Terminal, error) {
	var t Terminal
	err := c.Call(ctx, "terminal.kill", map[string]string{"terminal": terminal}, &t)
	return t, err
}

// Label sets labels on a terminal; an empty value removes one.
func (c *Client) Label(ctx context.Context, terminal string, labels map[string]string) error {
	return c.Call(ctx, "terminal.label", map[string]any{"terminal": terminal, "labels": labels}, nil)
}

// Keep sets whether a live terminal is brought back after a loss.
func (c *Client) Keep(ctx context.Context, terminal string, keep bool) error {
	return c.Call(ctx, "terminal.keep", map[string]any{"terminal": terminal, "keep": keep}, nil)
}

// Read returns a terminal's screen plus lines of history, as text.
func (c *Client) Read(ctx context.Context, terminal string, lines int) (string, error) {
	var r struct {
		Text string `json:"text"`
	}
	err := c.Call(ctx, "terminal.read", map[string]any{"terminal": terminal, "lines": lines}, &r)
	return r.Text, err
}

// Event is one notification of events.subscribe: an event (Type set), a heartbeat, or missed
// (Method "missed": events were dropped, take a fresh look).
type Event struct {
	Method   string `json:"-"`
	Seq      uint64 `json:"seq"`
	Type     string `json:"type"`
	Terminal string `json:"terminal"`
}

// Subscribe follows the events of the terminals carrying all of labels until ctx ends or the
// core goes away, calling on for each notification; the first call is a "missed" one, standing
// for the snapshot the subscription starts from.
func (c *Client) Subscribe(ctx context.Context, labels map[string]string, on func(Event)) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.socket())
	if err != nil {
		return fmt.Errorf("%w (%s): %v", ErrNoCore, c.socket(), err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "events.subscribe",
		"params": map[string]any{"labels": labels}})
	if _, err := conn.Write(append(req, '\n')); err != nil {
		return err
	}
	r := bufio.NewReaderSize(conn, 1<<20)
	first := true
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return err
		}
		var msg struct {
			Method string         `json:"method"`
			Params jsontext.Value `json:"params"`
			Error  *RPCError      `json:"error"`
		}
		if json.Unmarshal(line, &msg, json.RejectUnknownMembers(false)) != nil {
			continue
		}
		if msg.Error != nil {
			return msg.Error
		}
		if first {
			first = false
			on(Event{Method: "missed"})
			continue
		}
		ev := Event{Method: msg.Method}
		if len(msg.Params) > 0 {
			json.Unmarshal(msg.Params, &ev, json.RejectUnknownMembers(false))
		}
		on(ev)
	}
}
