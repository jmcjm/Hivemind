package peers

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jmcjm/Hivemind/internal/paths"
)

// Envelope kinds and receipt requests.
const (
	KindPeer    = "peer"
	KindReceipt = "receipt"

	ReceiptNone      = "none"
	ReceiptDelivered = "delivered"
	ReceiptRead      = "read"
)

// MaxText caps body plus attachments of one envelope.
const MaxText = 64 << 10

// maxWire caps what receive reads from stdin: the text and its JSON escaping.
const maxWire = 8 * MaxText

// Party is one end of a letter: a machine, a front on it (its label; "default" for the default
// front), and a name there (coord, or a drone where a peer rule allows it).
type Party struct {
	Machine string `json:"machine"`
	Front   string `json:"front"`
	Name    string `json:"name"`
}

// Address is the party as hive peer send takes it: coord@stacja, wms:coord@stacja.
func (p Party) Address() string {
	if p.Front == "" || p.Front == paths.DefaultLabel {
		return p.Name + "@" + p.Machine
	}
	return p.Front + ":" + p.Name + "@" + p.Machine
}

// Attachment is a text attached to a letter.
type Attachment struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// Envelope is one letter between coordinators on two machines, the same on every transport.
type Envelope struct {
	V           int          `json:"v"`
	ID          string       `json:"id"`
	Thread      string       `json:"thread"`
	InReplyTo   string       `json:"in_reply_to,omitempty"`
	From        Party        `json:"from"`
	To          Party        `json:"to"`
	Kind        string       `json:"kind"`
	Subject     string       `json:"subject"`
	Body        string       `json:"body"`
	SentAt      string       `json:"sent_at"`
	Receipt     string       `json:"receipt"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

// Marshal is the envelope as it travels: compact JSON, <, > and & escaped, so it can sit inside
// an HTML comment.
func (e Envelope) Marshal() []byte {
	b, _ := json.Marshal(e, jsontext.EscapeForHTML(true))
	return b
}

// ParseEnvelope reads an envelope; members it does not know are ignored.
func ParseEnvelope(b []byte) (Envelope, error) {
	var e Envelope
	if err := json.Unmarshal(b, &e); err != nil {
		return e, fmt.Errorf("not an envelope: %v", err)
	}
	return e, e.Check()
}

// TextSize is the size of body plus attachments.
func (e Envelope) TextSize() int {
	n := len(e.Body)
	for _, a := range e.Attachments {
		n += len(a.Name) + len(a.Text)
	}
	return n
}

// Check validates an envelope as receive and send take it.
func (e Envelope) Check() error {
	switch {
	case e.V != 1:
		return fmt.Errorf("envelope version %d, want 1", e.V)
	case !ValidID(e.ID):
		return errors.New("envelope id missing or malformed")
	case !ValidID(e.Thread):
		return errors.New("thread missing or malformed")
	case e.InReplyTo != "" && !ValidID(e.InReplyTo):
		return errors.New("in_reply_to malformed")
	case e.Kind != KindPeer && e.Kind != KindReceipt:
		return fmt.Errorf("kind %q is neither peer nor receipt", e.Kind)
	case e.Kind == KindReceipt && e.InReplyTo == "":
		return errors.New("a receipt names the letter it acknowledges in in_reply_to")
	case strings.TrimSpace(e.Subject) == "":
		return errors.New("subject missing")
	case strings.IndexFunc(e.Subject, isControl) >= 0:
		return errors.New("the subject holds control characters (a newline among them)")
	case e.TextSize() > MaxText:
		return fmt.Errorf("body and attachments are %d bytes, the limit is %d", e.TextSize(), MaxText)
	}
	switch e.Receipt {
	case ReceiptNone, ReceiptDelivered, ReceiptRead:
	default:
		return fmt.Errorf("receipt %q is none of none, delivered, read", e.Receipt)
	}
	for _, p := range []Party{e.From, e.To} {
		if !ValidMachine(p.Machine) || !validFrontLabel(p.Front) || !validName(p.Name) {
			return fmt.Errorf("party %q is malformed", p.Address())
		}
	}
	for _, a := range e.Attachments {
		if a.Name == "" || strings.ContainsAny(a.Name, "/\x00\n") || strings.ContainsRune(a.Text, 0) {
			return errors.New("an attachment is malformed (a name without / or newlines, text without NUL bytes)")
		}
	}
	return nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

// Text is what the recipient reads: the body, then each attachment under a header line.
func (e Envelope) Text() string {
	s := e.Body
	for _, a := range e.Attachments {
		s += "\n\n--- attachment: " + a.Name + " ---\n" + strings.TrimRight(a.Text, "\n")
	}
	return s
}

// ValidID is an envelope or thread id: 1–80 of [A-Za-z0-9._-], not starting with a dot.
func ValidID(s string) bool {
	if s == "" || len(s) > 80 || s[0] == '.' {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// ValidMachine is a machine (peer) name: 1–63 of [a-z0-9._-], starting with a letter or digit.
func ValidMachine(s string) bool {
	if s == "" || len(s) > 63 {
		return false
	}
	for i, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case (c == '-' || c == '.' || c == '_') && i > 0:
		default:
			return false
		}
	}
	return true
}

func validFrontLabel(s string) bool { return s == paths.DefaultLabel || paths.ValidFront(s) }

// validName is a mailbox name a peer may write to: coord or a drone-like name.
func validName(s string) bool {
	if s == "" || len(s) > 64 || strings.ContainsAny(s, "/:@ \t\n\x00") || s[0] == '.' || s == "all" {
		return false
	}
	return utf8.ValidString(s)
}

// ParseTarget reads a remote address: [<front>:]<name>@<machine>. Split on the last @ first,
// then on the first colon, as hive send reads <front>:<name>.
func ParseTarget(s string) (Party, error) {
	i := strings.LastIndex(s, "@")
	if i < 0 {
		return Party{}, fmt.Errorf("%q is not a peer address — want coord@<peer> or <front>:coord@<peer>", s)
	}
	p := Party{Machine: s[i+1:], Front: paths.DefaultLabel, Name: s[:i]}
	if f, n, ok := strings.Cut(p.Name, ":"); ok {
		p.Front, p.Name = f, n
	}
	if p.Front == "" {
		p.Front = paths.DefaultLabel
	}
	if !ValidMachine(p.Machine) || !validFrontLabel(p.Front) || !validName(p.Name) {
		return Party{}, fmt.Errorf("%q is not a peer address — want coord@<peer> or <front>:coord@<peer>", s)
	}
	return p, nil
}

// NewID is a UUIDv7: time-ordered, so envelope files and log lines sort by creation.
func NewID() string {
	var b [16]byte
	rand.Read(b[:])
	ms := uint64(time.Now().UnixMilli())
	for i := range 6 {
		b[i] = byte(ms >> (8 * (5 - i)))
	}
	b[6] = b[6]&0x0f | 0x70
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// secretPatterns are what the secret scan refuses to send: credentials that are recognisable by
// their form. A coordinator names where a secret lives instead of sending it.
var secretPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"a private key", regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----`)},
	{"an AWS access key", regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{"a GitHub token", regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{40,})\b`)},
	{"a GitLab token", regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`)},
	{"a Slack token", regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`)},
	{"a Slack webhook", regexp.MustCompile(`hooks\.slack\.com/services/T[A-Za-z0-9]+/B[A-Za-z0-9]+/[A-Za-z0-9]+`)},
	{"an API key (sk-…)", regexp.MustCompile(`\bsk-(ant-|proj-|live_|test_)?[A-Za-z0-9_-]{20,}`)},
	{"a Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{"a JSON Web Token", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)},
	{"a password or token assignment", regexp.MustCompile(`(?i)(password|passwd|pwd|secret|api[_-]?key|access[_-]?token|auth[_-]?token|client[_-]?secret)\s*[:=]\s*['"]?[^\s'"<>]{8,}`)},
	{"credentials in a URL", regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^/\s:@]+:[^/\s:@]{3,}@`)},
}

// ScanSecrets names the first thing in the envelope that looks like a secret, and where: "" when
// nothing does.
func ScanSecrets(e Envelope) string {
	parts := []struct{ where, text string }{{"subject", e.Subject}, {"body", e.Body}}
	for _, a := range e.Attachments {
		parts = append(parts, struct{ where, text string }{"attachment " + a.Name, a.Text})
	}
	for _, p := range parts {
		for _, s := range secretPatterns {
			if loc := s.re.FindStringIndex(p.text); loc != nil {
				line := strings.Count(p.text[:loc[0]], "\n") + 1
				return fmt.Sprintf("%s in the %s, line %d", s.name, p.where, line)
			}
		}
	}
	return ""
}
