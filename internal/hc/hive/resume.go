package hive

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"strconv"
	"strings"
)

// The core's limits on one OSC 7577 report (herdr-core src/resume/protocol.rs): the whole frame,
// and the words of argv.
const (
	oscFrameLimit = 8192
	oscArgvLimit  = 64
)

// resumeReport is the hook that tells the core how to bring a session back after a core stop, a
// crash or a reboot: a signed OSC 7577 report written to the session's own terminal, naming its
// Claude Code as the owner. The command is built from the recorded argv (Session.Argv), never from
// the process's command line, which holds a drone's brief prompt: a resumed drone must not get it
// again. It runs on SessionStart (a new id after /clear, a resume) and UserPromptSubmit (the first
// prompt makes a transcript, so --resume becomes possible).
func (e *Env) resumeReport(p payload) {
	token := e.Getenv("OSC7577_TOKEN")
	if token == "" || p.SessionID == "" {
		return
	}
	path := e.coordPath()
	if d := e.Getenv("HIVE_DRONE"); d != "" {
		path = e.metaPath(d)
	}
	s, err := readSession(path)
	if err != nil || len(s.Argv) == 0 {
		return
	}
	launch := s.SessionID == p.SessionID
	if !launch {
		s.SessionID = p.SessionID
		writeSession(path, s)
	}
	owner := hookOwner()
	if owner <= 1 {
		return
	}
	tty, err := os.Readlink("/proc/" + strconv.Itoa(owner) + "/fd/0")
	if err != nil || !strings.HasPrefix(tty, "/dev/pts/") {
		return
	}
	cwd := s.Cwd
	if cwd == "" {
		cwd, _ = os.Readlink("/proc/" + strconv.Itoa(owner) + "/cwd")
	}
	// Only the launched process can still be without its first prompt. A /clear or compact makes a
	// new id whose transcript lands just after this hook: a --session-id for it would be refused
	// as "already in use" and would send the brief again.
	resumable := !(p.Event == "SessionStart" && p.Source == "startup" && launch)
	if !resumable && p.TranscriptPath != "" {
		_, err := os.Stat(p.TranscriptPath)
		resumable = err == nil
	}
	frame, ok := oscResume(owner, e.Now().Unix(), ResumeArgv(s.Argv, p.SessionID, s.Prompt, resumable), cwd, token)
	if !ok {
		return
	}
	f, err := os.OpenFile(tty, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return
	}
	defer f.Close()
	f.WriteString(frame)
}

// oscResume is a signed OSC 7577 "set" report: pid, time, argv and cwd, each value base64, signed
// as sha256(body ":" token). False when the core would refuse it for its size.
func oscResume(pid int, now int64, argv []string, cwd, token string) (string, bool) {
	if len(argv) == 0 || len(argv) > oscArgvLimit {
		return "", false
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	words := make([]string, len(argv))
	for i, a := range argv {
		words[i] = b64(a)
	}
	body := "pid=" + strconv.Itoa(pid) + ":time=" + strconv.FormatInt(now, 10) + ":argv=" + strings.Join(words, ",")
	if cwd != "" {
		body += ":cwd=" + b64(cwd)
	}
	sum := sha256.Sum256([]byte(body + ":" + token))
	frame := "\x1b]7577;" + body + ":mac=" + hex.EncodeToString(sum[:]) + "\x1b\\"
	return frame, len(frame) <= oscFrameLimit
}
