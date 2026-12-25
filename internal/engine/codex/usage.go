package codex

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/jmcjm/Hivemind/internal/engine"
)

var _ engine.UsageReader = Engine{}

// The limits of a codex account come from codex's app-server, a JSON-RPC server on stdio that
// answers them without a model turn and without a terminal: initialize, initialized, then
// account/read (who is logged in) and account/rateLimits/read. One request or reply per line;
// notifications ("method" without "id") come in between and are skipped. The app-server is marked
// experimental: a reply hc-hive does not understand leaves the account blind, never unusable.

// usageRequests are the lines written to the app-server, in order.
var usageRequests = []string{
	`{"id":1,"method":"initialize","params":{"clientInfo":{"name":"hive","version":"1"}}}`,
	`{"method":"initialized"}`,
	`{"id":2,"method":"account/read","params":{}}`,
	`{"id":3,"method":"account/rateLimits/read","params":{"excludeResetCreditDetails":true}}`,
}

type rpcReply struct {
	ID     *int64         `json:"id"`
	Method string         `json:"method"`
	Result jsontext.Value `json:"result"`
	Error  *struct {
		Code    int64  `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type rateWindow struct {
	UsedPercent        float64 `json:"usedPercent"`
	WindowDurationMins int64   `json:"windowDurationMins"`
	ResetsAt           int64   `json:"resetsAt"`
}

type rateLimitsReply struct {
	OrdinaryUsageAllowed *bool         `json:"ordinaryUsageAllowed"`
	RateLimits           *rateSnapshot `json:"rateLimits"`
	// RateLimitsByLimitId is every metered bucket by its limit id: the account-wide one (the
	// bucket RateLimits mirrors, "codex") and one per model that has limits of its own.
	RateLimitsByLimitId map[string]*rateSnapshot `json:"rateLimitsByLimitId"`
}

type rateSnapshot struct {
	LimitID              *string     `json:"limitId"`
	LimitName            *string     `json:"limitName"`
	NormalModelSlug      *string     `json:"normalModelSlug"`
	Primary              *rateWindow `json:"primary"`
	Secondary            *rateWindow `json:"secondary"`
	PlanType             string      `json:"planType"`
	RateLimitReachedType *string     `json:"rateLimitReachedType"`
}

// windows are the windows of a bucket, primary first.
func (s *rateSnapshot) windows() []engine.LimitWindow {
	var out []engine.LimitWindow
	for _, w := range []*rateWindow{s.Primary, s.Secondary} {
		if w != nil {
			out = append(out, engine.LimitWindow{UsedPct: w.UsedPercent, Minutes: w.WindowDurationMins, ResetsAt: w.ResetsAt})
		}
	}
	return out
}

// name is what the bucket is called: its limitName, else its model, else its limit id.
func (s *rateSnapshot) name(id string) string {
	for _, p := range []*string{s.LimitName, s.NormalModelSlug} {
		if p != nil && strings.TrimSpace(*p) != "" {
			return strings.TrimSpace(*p)
		}
	}
	return id
}

type accountReply struct {
	Account *struct {
		Type  string `json:"type"`
		Email string `json:"email"`
	} `json:"account"`
}

// Usage reads the limits of the codex account in dir (its CODEX_HOME). The caller's context bounds
// the whole exchange; the app-server and anything it started are killed when it ends.
func (Engine) Usage(ctx context.Context, dir string) (engine.Limits, error) {
	cmd := exec.CommandContext(ctx, "codex", "app-server")
	cmd.Env = append(withoutEnv(os.Environ(), "CODEX_HOME"), "CODEX_HOME="+dir)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return engine.Limits{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return engine.Limits{}, err
	}
	var stderr strings.Builder
	cmd.Stderr = &limitWriter{w: &stderr, n: 4 << 10}
	if err := cmd.Start(); err != nil {
		return engine.Limits{}, fmt.Errorf("codex app-server did not start: %s", err)
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			stdin.Close()
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			_ = cmd.Wait()
		}
	}
	defer stop()
	go func() {
		for _, r := range usageRequests {
			if _, err := io.WriteString(stdin, r+"\n"); err != nil {
				return
			}
		}
	}()
	replies := map[int64]rpcReply{}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for len(replies) < 2 && sc.Scan() {
		var r rpcReply
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.ID == nil || (*r.ID != 2 && *r.ID != 3) {
			continue
		}
		replies[*r.ID] = r
	}
	if len(replies) < 2 {
		stop() // stderr is complete, and no longer written to, once the process is reaped
		if ctx.Err() != nil {
			return engine.Limits{}, errors.New("codex app-server gave no answer in time")
		}
		why := tidy(lastLine(stderr.String()))
		if why == "" {
			why = "it exited without answering"
		}
		return engine.Limits{}, fmt.Errorf("codex app-server gave no limits: %s", why)
	}
	return limitsFrom(replies[2], replies[3])
}

// limitsFrom reads the replies to account/read and account/rateLimits/read.
func limitsFrom(acc, rl rpcReply) (engine.Limits, error) {
	if acc.Error == nil {
		var a accountReply
		if err := json.Unmarshal(acc.Result, &a); err != nil {
			return engine.Limits{}, fmt.Errorf("codex app-server: account/read not understood: %s", err)
		}
		if a.Account == nil {
			return engine.Limits{}, engine.LoggedOut("codex is not logged in")
		}
	}
	if rl.Error != nil {
		if strings.Contains(rl.Error.Message, "authentication required") {
			return engine.Limits{}, engine.LoggedOut("codex is not logged in (" + rl.Error.Message + ")")
		}
		return engine.Limits{}, fmt.Errorf("codex app-server: account/rateLimits/read failed: %s", rl.Error.Message)
	}
	var r rateLimitsReply
	if err := json.Unmarshal(rl.Result, &r); err != nil || r.RateLimits == nil {
		why := "no rateLimits"
		if err != nil {
			why = err.Error()
		}
		return engine.Limits{}, fmt.Errorf("codex app-server: account/rateLimits/read not understood: %s", why)
	}
	l := engine.Limits{Plan: r.RateLimits.PlanType, Windows: r.RateLimits.windows()}
	// The other buckets are the models with limits of their own, sorted by limit id: the map has
	// no order of its own.
	main := "codex"
	if r.RateLimits.LimitID != nil && *r.RateLimits.LimitID != "" {
		main = *r.RateLimits.LimitID
	}
	ids := make([]string, 0, len(r.RateLimitsByLimitId))
	for id, b := range r.RateLimitsByLimitId {
		if id != main && b != nil {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		b := r.RateLimitsByLimitId[id]
		if w := b.windows(); len(w) > 0 {
			l.Models = append(l.Models, engine.ModelLimit{Name: b.name(id), Windows: w})
		}
	}
	l.Reached = r.RateLimits.RateLimitReachedType != nil && *r.RateLimits.RateLimitReachedType != "" ||
		r.OrdinaryUsageAllowed != nil && !*r.OrdinaryUsageAllowed
	return l, nil
}

// Email is the address in the id token of the account's auth.json; "" when there is none.
func (Engine) Email(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "auth.json"))
	if err != nil {
		return ""
	}
	var a struct {
		Tokens *struct {
			IDToken string `json:"id_token"`
		} `json:"tokens"`
	}
	if json.Unmarshal(data, &a) != nil || a.Tokens == nil {
		return ""
	}
	parts := strings.Split(a.Tokens.IDToken, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var claims struct {
		Email string `json:"email"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return ""
	}
	return claims.Email
}

// tidy makes a line of the app-server's stderr fit the usage cache and the accounts table, where
// it ends up: terminal escapes and other control characters go, runs of blanks shrink to one, and
// it is cut to reasonMax characters.
func tidy(s string) string {
	s = ansiEscape.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || !unicode.IsPrint(r) && r != ' ' {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > reasonMax {
		s = string(r[:reasonMax-1]) + "…"
	}
	return s
}

// reasonMax is the longest stderr line tidy keeps.
const reasonMax = 200

// ansiEscape matches the terminal's CSI and OSC sequences.
var ansiEscape = regexp.MustCompile(`\x1b(\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)?)`)

func lastLine(s string) string {
	s = strings.TrimRight(s, "\n")
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// limitWriter keeps the first n bytes written to it and drops the rest.
type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}
