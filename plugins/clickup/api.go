package clickup

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// DefaultAPI is ClickUp's API v2; HIVE_CLICKUP_API names another base URL (the tests' fake).
const DefaultAPI = "https://api.clickup.com/api/v2"

// Tries is how many attempts a call makes when ClickUp is unavailable or rate limits it.
const Tries = 4

// Outcome of a call, as the bash cu_api returned it.
const (
	OK          = 0
	Refused     = 1 // ClickUp refused the call (its message in the error)
	Unavailable = 2 // no token, network down, 5xx, a rejected token, a rate limit past the retries
	NotFound    = 3 // the object does not exist (ClickUp answers 401 OAUTH_027 for a task id nobody has)
)

// APIError is a failed call: Code is Refused, Unavailable or NotFound.
type APIError struct {
	Code int
	Msg  string
}

func (e *APIError) Error() string { return e.Msg }

// Code is the outcome of err: OK for nil, the APIError's code, else Unavailable.
func Code(err error) int {
	if err == nil {
		return OK
	}
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return Unavailable
}

// Client talks to ClickUp. It reads the token once (Ready). A deadline, when set, bounds every
// attempt and every wait: no attempt starts after it.
type Client struct {
	Cfg      *Config
	Base     string
	Deadline time.Time // zero: none
	Tries    int
	// Stop, when set and true, ends the work: no attempt starts after it (the one under way ends).
	Stop func() bool
	// DryRun, when set, gets every call but a GET in place of ClickUp: the call is never sent and
	// succeeds with an empty body. Set it with EnableDryRun, so later reads see the writes.
	DryRun func(method, path string, body []byte)
	dry    *dryOverlay

	auth    string
	noToken bool // the token source failed once: no second attempt in the process
	http    *http.Client

	spaceTags map[string]bool       // the space's tags, read once
	statuses  map[string][]string   // a list's statuses, read once each
	sleep     func(d time.Duration) // tests shorten waits
}

// NewClient is a client for cfg, its base URL from HIVE_CLICKUP_API.
func NewClient(cfg *Config) *Client {
	base := strings.TrimRight(os.Getenv("HIVE_CLICKUP_API"), "/")
	if base == "" {
		base = DefaultAPI
	}
	tr := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		MaxIdleConnsPerHost: 4,
	}
	return &Client{Cfg: cfg, Base: base, Tries: Tries, http: &http.Client{Transport: tr},
		statuses: map[string][]string{}, sleep: time.Sleep}
}

// Within is how many whole seconds of n are left before the deadline: n without one, 0 once it
// passed.
func (c *Client) Within(n int) int {
	if c.Deadline.IsZero() {
		return n
	}
	left := int(time.Until(c.Deadline) / time.Second)
	if left < 0 {
		left = 0
	}
	return min(left, n)
}

func (c *Client) stopped() bool { return c.Stop != nil && c.Stop() }

// Spent reports whether the deadline came: no call is made after it.
func (c *Client) Spent() bool { return !c.Deadline.IsZero() && c.Within(1) == 0 }

// Ready reads the token once per process: token_cmd (its first line; at most 60 s, less when the
// deadline is nearer) or token_file. A failure is kept: the token source is not asked twice.
func (c *Client) Ready() error {
	if c.auth != "" {
		return nil
	}
	if c.noToken {
		return &APIError{Unavailable, "no API token"}
	}
	fail := func(format string, a ...any) error {
		c.noToken = true
		return &APIError{Unavailable, fmt.Sprintf(format, a...)}
	}
	var tok []byte
	if cmd := c.Cfg.Get("token_cmd"); cmd != "" {
		limit := c.Within(60)
		if limit <= 0 {
			return &APIError{Unavailable, "no time left to run token_cmd"}
		}
		out, errOut, err := runTokenCmd(cmd, time.Duration(limit)*time.Second)
		if err != nil {
			return fail("token_cmd failed: %s", lastLine(errOut))
		}
		tok = out
	} else {
		file := c.Cfg.Get("token_file")
		if strings.HasPrefix(file, "~") {
			file = os.Getenv("HOME") + file[1:]
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return fail("cannot read token_file %s", file)
		}
		tok = b
	}
	if len(tok) == 0 {
		return fail("the token source gave no token")
	}
	line, _, _ := bytes.Cut(tok, []byte("\n"))
	c.auth = strings.ReplaceAll(string(line), "\r", "")
	clear(tok)
	return nil
}

// runTokenCmd runs bash -c cmd with no stdin, ended (with whatever it started) after limit.
func runTokenCmd(cmd string, limit time.Duration) (stdout, stderr []byte, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	x := exec.CommandContext(ctx, "bash", "-c", cmd)
	x.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	x.Cancel = func() error { return syscall.Kill(-x.Process.Pid, syscall.SIGKILL) }
	x.WaitDelay = time.Second
	var o, e bytes.Buffer
	x.Stdout, x.Stderr = &o, &e
	err = x.Run()
	return o.Bytes(), e.Bytes(), err
}

func lastLine(b []byte) string {
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	return lines[len(lines)-1]
}

// Call is one API call: the response body, or an *APIError. body is JSON-encoded when not nil.
func (c *Client) Call(method, path string, body any) ([]byte, error) {
	return c.call(method, path, body, nil)
}

// Guarded is Call for a write whose attempt may land although its answer is lost (a timeout, a
// 5xx): before every retry that does not follow a 429, guard looks whether the write is there (its
// own calls one attempt each, see Once), and its true ends the call as done, with an empty body.
func (c *Client) Guarded(method, path string, body any, guard func() bool) ([]byte, error) {
	return c.call(method, path, body, guard)
}

// Once is the client for a guard's own calls: one attempt each.
func (c *Client) Once() *Client {
	o := *c
	o.Tries = 1
	return &o
}

func (c *Client) call(method, path string, body any, guard func() bool) ([]byte, error) {
	if c.auth == "" {
		return nil, &APIError{Unavailable, "no API token (Ready failed or was not called)"}
	}
	var data []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, &APIError{Refused, fmt.Sprintf("%s %s: %v", method, path, err)}
		}
		data = b
	}
	if c.DryRun != nil && method != "GET" {
		if c.dry != nil {
			c.dry.note(method, path, data)
		}
		c.DryRun(method, path, data)
		return nil, nil
	}
	code := ""
	for attempt := 1; attempt <= c.Tries; attempt++ {
		limit := c.Within(30)
		if limit <= 0 || c.stopped() {
			break
		}
		if attempt > 1 && code != "429" && guard != nil && guard() {
			return nil, nil
		}
		status, hdr, out, err := c.do(method, path, data, time.Duration(limit)*time.Second)
		code = "000"
		if err == nil {
			code = strconv.Itoa(status)
		}
		var wait int
		switch {
		case err == nil && status >= 200 && status < 300:
			if c.dry != nil && method == "GET" {
				out = c.dry.patch(c.Cfg, path, out)
			}
			return out, nil
		case code == "429":
			reset, _ := strconv.ParseInt(digits(hdr.Get("X-Ratelimit-Reset")), 10, 64)
			wait = int(reset - time.Now().Unix())
			wait = max(1, min(wait, 60))
		case code == "000" || status >= 500:
			wait = attempt * 2
		default:
			e := errText(out)
			suffix := ""
			if e != "" {
				suffix = " (" + e + ")"
			}
			if status == 404 || strings.Contains(e, "ITEM_0") || strings.Contains(e, "OAUTH_027") {
				return nil, &APIError{NotFound, fmt.Sprintf("%s %s: not found%s", method, path, suffix)}
			}
			if status == 401 {
				return nil, &APIError{Unavailable, fmt.Sprintf("%s %s: the token was rejected%s", method, path, suffix)}
			}
			return nil, &APIError{Refused, fmt.Sprintf("%s %s: HTTP %d%s", method, path, status, suffix)}
		}
		if attempt < c.Tries {
			c.sleep(time.Duration(c.Within(wait)) * time.Second)
		}
	}
	if code == "" {
		code = "000"
	}
	return nil, &APIError{Unavailable, fmt.Sprintf("%s %s: ClickUp unavailable (last HTTP %s)", method, path, code)}
}

// do makes one attempt within limit; err is a transport failure (curl's 000).
func (c *Client) do(method, path string, data []byte, limit time.Duration) (int, http.Header, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	var rd io.Reader
	if data != nil {
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, rd)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Authorization", c.auth)
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, resp.Header, out, nil
}

func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// errText is ClickUp's err and ECODE of an error body, joined by a space.
func errText(body []byte) string {
	var e struct {
		Err   *string `json:"err"`
		ECODE *string `json:"ECODE"`
	}
	if json.Unmarshal(body, &e) != nil {
		return ""
	}
	var parts []string
	for _, p := range []*string{e.Err, e.ECODE} {
		if p != nil {
			parts = append(parts, *p)
		}
	}
	return strings.Join(parts, " ")
}
