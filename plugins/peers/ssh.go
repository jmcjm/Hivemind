package peers

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Reply is what hive peer receive prints: {"ok":true,"id","delivered":"<front>"}.
type Reply struct {
	OK        bool   `json:"ok"`
	ID        string `json:"id,omitempty"`
	Delivered string `json:"delivered,omitempty"`
	Duplicate bool   `json:"duplicate,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Exit codes of hive peer receive.
const (
	ExitRefused   = 3 // the ACL or the key binding refused the letter
	ExitMalformed = 4 // not a valid envelope
)

// Refusal is a letter the other side will never take: retrying it is pointless.
type Refusal struct{ Msg string }

func (r *Refusal) Error() string { return r.Msg }

// IsRefusal reports whether err is a Refusal.
func IsRefusal(err error) bool {
	var r *Refusal
	return errors.As(err, &r)
}

// sshSend hands the envelope to the peer's hive over ssh: ssh -o BatchMode=yes -T <target>
// <command>, the envelope on stdin, no remote shell quoting of its text. On the peer the key's
// authorized_keys entry should force `hive peer receive --peer <this machine>`; the command
// sent here only runs for a key without one, and the peer then labels the mail unverified.
func (p *Peers) sshSend(ctx context.Context, t Transport, e Envelope) (Reply, error) {
	ctx, cancel := context.WithTimeout(ctx, t.Timeout(30*time.Second))
	defer cancel()
	ssh := p.H.Setting("HIVE_PEER_SSH", "ssh")
	remote := t.Param("command", `"$HOME/.local/bin/hive" peer receive`)
	cmd := exec.CommandContext(ctx, ssh, "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-T", t.Params["target"], remote)
	cmd.Stdin = bytes.NewReader(e.Marshal())
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var r Reply
	_ = json.Unmarshal(bytes.TrimSpace(lastLine(out.Bytes())), &r)
	why := strings.TrimSpace(r.Error)
	if why == "" {
		why = firstLineOf(errb.String())
	}
	var ee *exec.ExitError
	switch {
	case err == nil && r.OK:
		return r, nil
	case err == nil:
		return r, fmt.Errorf("ssh %s: the peer's reply is not ok: %s", t.Params["target"], strings.TrimSpace(out.String()))
	case ctx.Err() != nil:
		return r, fmt.Errorf("ssh %s: no answer within %s", t.Params["target"], t.Timeout(30*time.Second))
	case errors.As(err, &ee) && ee.ExitCode() == ExitRefused:
		return r, &Refusal{Msg: "refused by " + t.Params["target"] + ": " + why}
	case errors.As(err, &ee) && ee.ExitCode() == ExitMalformed:
		return r, &Refusal{Msg: "rejected as malformed by " + t.Params["target"] + ": " + why}
	}
	return r, fmt.Errorf("ssh %s: %v: %s", t.Params["target"], err, why)
}

func lastLine(b []byte) []byte {
	b = bytes.TrimRight(b, "\n")
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		return b[i+1:]
	}
	return b
}

func firstLineOf(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(l)
}
