// Package clickupfake is a small ClickUp API v2 over files in a directory, for tests. It is the Go
// port of tests/clickup/fake-bin/curl and keeps that fake's files, faults and quirks, so a Go client
// talking HTTP to it is tested against the same behaviour the bash client was.
//
// Files in the directory:
//
//	tasks/<id>.json      a task (id, name, status{status,type}, tags[{name}], parent, list{id},
//	                     date_updated, text_content, markdown_description, checklists, linked_tasks, ...)
//	comments/<id>.json   its comments, newest first; a GET gives 25, older ones after start_id
//	space-tags.json      the space's tags
//	statuses.json        the list's statuses; statuses-<list>.json those of a list with its own
//	seq                  the last task number handed out (t101 is the first)
//	requests.log         every request that got past the network faults: "<METHOD> <path> <body>"
//
// Faults: down, hang, hangwrites, slow, stall, edit, fail, 429, refuse and lost, described where
// they are handled in ServeHTTP and dispatch.
package clickupfake

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Prefix is the path every route lives under; a client's base URL is http://<host>/api/v2.
const Prefix = "/api/v2"

// Token is the only API token the fake accepts.
const Token = "pk_fake_SECRET_TOKEN"

// hangLimit is how long a hanging request is held when the client never gives up, as the bash
// fake's sleep without --max-time.
const hangLimit = 300 * time.Second

// Server serves the fake API over the files in one directory.
type Server struct {
	dir string
	mu  sync.Mutex
}

// New returns a fake over the files in dir.
func New(dir string) *Server { return &Server{dir: dir} }

type reply struct {
	code int
	body string
}

func (s *Server) file(name string) string { return filepath.Join(s.dir, name) }

func (s *Server) exists(name string) bool {
	_, err := os.Stat(s.file(name))
	return err == nil
}

// nonEmpty is bash's `[ -s file ]`.
func (s *Server) nonEmpty(name string) bool {
	st, err := os.Stat(s.file(name))
	return err == nil && st.Size() > 0
}

// abort drops the connection without an answer: the client sees a transport error, as when curl
// could not connect or timed out.
func abort() { panic(http.ErrAbortHandler) }

// sleep waits d, or less if the client gives up first; it reports whether the client is still there.
func sleep(r *http.Request, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-r.Context().Done():
		return false
	}
}

func seconds(s string) time.Duration {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || f < 0 {
		return 0
	}
	return time.Duration(f * float64(time.Second))
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The body is read first: until it is consumed the server does not notice a client that hangs
	// up, and the hang faults rely on that notice to free the handler. Command substitution in the
	// bash fake dropped trailing newlines from the body; so does this.
	body, _ := io.ReadAll(r.Body)
	data := strings.TrimRight(string(body), "\n")
	target, query, _ := strings.Cut(r.RequestURI, "?")
	path := strings.TrimPrefix(target, Prefix)

	// Network faults come before the lock and the log, as in the bash fake: such a request never
	// reached ClickUp.
	if s.exists("down") {
		abort()
	}
	if s.exists("hang") || (s.exists("hangwrites") && r.Method != http.MethodGet) {
		sleep(r, hangLimit)
		abort()
	}
	if s.nonEmpty("slow") {
		b, _ := os.ReadFile(s.file("slow"))
		if !sleep(r, seconds(string(b))) {
			abort()
		}
	}
	if s.nonEmpty("stall") {
		for _, line := range s.lines("stall") {
			f := fields(line, 3)
			if f[1] == r.Method && match(f[2], path) && !sleep(r, seconds(f[0])) {
				abort()
			}
		}
	}

	// One request at a time, so two writers do not lose each other's write. The flock lets this
	// fake and the bash one share a directory.
	s.mu.Lock()
	defer s.mu.Unlock()
	if lf, err := os.OpenFile(s.file(".lock"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644); err == nil {
		defer lf.Close()
		_ = syscall.Flock(int(lf.Fd()), syscall.LOCK_EX)
	}
	if lf, err := os.OpenFile(s.file("requests.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		_, _ = io.WriteString(lf, r.Method+" "+path+" "+data+"\n")
		lf.Close()
	}

	rep := s.dispatch(r.Method, path, query, data, r.Header.Get("Authorization"))
	w.Header().Set("x-ratelimit-reset", strconv.FormatInt(time.Now().Unix(), 10))
	if rep.body != "" {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(rep.code)
	_, _ = io.WriteString(w, rep.body)
}

// lines gives the complete lines of a fault file. A last line without its newline is left out, as
// bash's `while read` loop leaves it out; a rewrite of the file then drops it too.
func (s *Server) lines(name string) []string {
	b, err := os.ReadFile(s.file(name))
	if err != nil {
		return nil
	}
	ls := strings.Split(string(b), "\n")
	return ls[:len(ls)-1]
}

// fields splits a line as `read -r a b ... rest` does: n-1 words, then the rest of the line.
func fields(line string, n int) []string {
	out := make([]string, n)
	rest := strings.TrimLeft(line, " \t")
	for i := 0; i < n-1; i++ {
		j := strings.IndexAny(rest, " \t")
		if j < 0 {
			out[i], rest = rest, ""
			break
		}
		out[i], rest = rest[:j], strings.TrimLeft(rest[j:], " \t")
	}
	out[n-1] = strings.TrimRight(rest, " \t")
	return out
}

// match is bash's `[[ $s == $glob ]]` for the patterns the fault files use: `*` matches any run of
// characters, `/` included (path.Match would stop at a slash), `?` any one character, and a
// backslash makes the next character literal.
func match(glob, s string) bool {
	g, t := []rune(glob), []rune(s)
	var rec func(i, j int) bool
	rec = func(i, j int) bool {
		for i < len(g) {
			switch g[i] {
			case '*':
				for i < len(g) && g[i] == '*' {
					i++
				}
				if i == len(g) {
					return true
				}
				for k := j; k <= len(t); k++ {
					if rec(i, k) {
						return true
					}
				}
				return false
			case '?':
				if j == len(t) {
					return false
				}
			case '\\':
				if i+1 < len(g) {
					i++
				}
				fallthrough
			default:
				if j == len(t) || g[i] != t[j] {
					return false
				}
			}
			i++
			j++
		}
		return j == len(t)
	}
	return rec(0, 0)
}

// count takes one from the counter in a fault file and reports whether there was one to take.
func (s *Server) count(name string) bool {
	if !s.nonEmpty(name) {
		return false
	}
	b, _ := os.ReadFile(s.file(name))
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n <= 0 {
		return false
	}
	_ = os.WriteFile(s.file(name), []byte(strconv.Itoa(n-1)+"\n"), 0o644)
	return true
}
