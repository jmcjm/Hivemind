package peers

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Conf is $HIVE_DIR/peers.conf:
//
//	self <machine>
//	peer <name> transport=ssh    target=<user@host> [command=<remote command>] [timeout=30s] [confidential=true|false]
//	peer <name> transport=github repo=<owner/repo> [front=<front>] [legacy_marker=<text>] [legacy_from=unmarked|marked]
//	                             [label=<issue label>] [signature=<last line>] [confidential=false|true]
//	accept <name> <front>[,<front>…]|* [drones]
//
// A peer may have several transport lines; the order is the order of preference. A value runs
// until the next key=, so a marker such as <!-- coord-fkwt --> needs no quoting. A word that
// starts with # starts a comment. Nothing is accepted from a peer without an accept line
// (default deny), and only mail to a front's coordinator unless the line ends in drones.
type Conf struct {
	Self    string
	Peers   map[string]*Peer
	Order   []string // peer names in file order
	Accepts []Accept
}

// Peer is a machine this one exchanges coordinator mail with.
type Peer struct {
	Name       string
	Transports []Transport
}

// Transport is one way to reach a peer.
type Transport struct {
	Kind   string // ssh or github
	Params map[string]string
	// Confidential transports may carry any mail; one that is not (github by default) is used
	// only when the sender names it with --via.
	Confidential bool
}

// Accept lets a peer write to fronts of this machine.
type Accept struct {
	Peer   string
	Fronts []string // labels; "*" is every front
	Drones bool
}

// Param is a transport parameter, def when unset.
func (t Transport) Param(k, def string) string {
	if v, ok := t.Params[k]; ok && v != "" {
		return v
	}
	return def
}

// Timeout is the transport's timeout= parameter, def when unset or unreadable.
func (t Transport) Timeout(def time.Duration) time.Duration {
	if d, err := time.ParseDuration(t.Params["timeout"]); err == nil && d > 0 {
		return d
	}
	return def
}

// ConfPath is where a machine keeps its peer configuration.
func ConfPath(hiveDir string) string { return filepath.Join(hiveDir, "peers.conf") }

// ErrNoConf: the machine has no peers.conf.
var ErrNoConf = errors.New("no peers.conf")

// LoadConf reads peers.conf. A missing file is ErrNoConf.
func LoadConf(hiveDir string) (*Conf, error) {
	b, err := os.ReadFile(ConfPath(hiveDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w (%s)", ErrNoConf, ConfPath(hiveDir))
	}
	if err != nil {
		return nil, err
	}
	return ParseConf(string(b))
}

// ParseConf parses the text of a peers.conf. Every problem is an error naming its line: a peer
// configuration that is half understood must not route mail.
func ParseConf(text string) (*Conf, error) {
	c := &Conf{Peers: map[string]*Peer{}}
	for i, raw := range strings.Split(text, "\n") {
		words := strings.Fields(raw)
		for j, w := range words {
			if strings.HasPrefix(w, "#") {
				words = words[:j]
				break
			}
		}
		if len(words) == 0 {
			continue
		}
		bad := func(format string, a ...any) error {
			return fmt.Errorf("peers.conf line %d: %s", i+1, fmt.Sprintf(format, a...))
		}
		switch words[0] {
		case "self":
			if len(words) != 2 || !ValidMachine(words[1]) {
				return nil, bad("want: self <machine>")
			}
			c.Self = words[1]
		case "peer":
			if len(words) < 3 || !ValidMachine(words[1]) {
				return nil, bad("want: peer <name> transport=<ssh|github> key=value…")
			}
			params, err := keyValues(words[2:])
			if err != nil {
				return nil, bad("%v", err)
			}
			t := Transport{Kind: params["transport"], Params: params}
			delete(params, "transport")
			switch t.Kind {
			case "ssh":
				if params["target"] == "" {
					return nil, bad("an ssh transport needs target=<user@host>")
				}
				t.Confidential = true
			case "github":
				if !validRepo(params["repo"]) {
					return nil, bad("a github transport needs repo=<owner>/<repo>")
				}
				switch params["legacy_from"] {
				case "", "unmarked", "marked":
				default:
					return nil, bad("legacy_from is unmarked or marked")
				}
			default:
				return nil, bad("transport is ssh or github, not %q", t.Kind)
			}
			switch params["confidential"] {
			case "":
			case "true", "yes":
				t.Confidential = true
			case "false", "no":
				t.Confidential = false
			default:
				return nil, bad("confidential is true or false")
			}
			p := c.Peers[words[1]]
			if p == nil {
				p = &Peer{Name: words[1]}
				c.Peers[p.Name] = p
				c.Order = append(c.Order, p.Name)
			}
			p.Transports = append(p.Transports, t)
		case "accept":
			if len(words) < 3 || len(words) > 4 || !ValidMachine(words[1]) || (len(words) == 4 && words[3] != "drones") {
				return nil, bad("want: accept <peer> <front>[,<front>…]|* [drones]")
			}
			a := Accept{Peer: words[1], Drones: len(words) == 4}
			for _, f := range strings.Split(words[2], ",") {
				if f != "*" && !validFrontLabel(f) {
					return nil, bad("%q is not a front", f)
				}
				a.Fronts = append(a.Fronts, f)
			}
			c.Accepts = append(c.Accepts, a)
		default:
			return nil, bad("unknown keyword %q (self, peer, accept)", words[0])
		}
	}
	return c, nil
}

// keyValues reads key=value words; a word without = continues the previous value.
func keyValues(words []string) (map[string]string, error) {
	out := map[string]string{}
	last := ""
	for _, w := range words {
		k, v, ok := strings.Cut(w, "=")
		if ok && validKey(k) {
			if _, dup := out[k]; dup {
				return nil, fmt.Errorf("%s= given twice", k)
			}
			out[k], last = v, k
			continue
		}
		if last == "" {
			return nil, fmt.Errorf("%q is not key=value", w)
		}
		out[last] += " " + w
	}
	return out, nil
}

func validKey(k string) bool {
	if k == "" {
		return false
	}
	for _, c := range k {
		if !(c >= 'a' && c <= 'z' || c == '_') {
			return false
		}
	}
	return true
}

func validRepo(r string) bool {
	o, n, ok := strings.Cut(r, "/")
	return ok && o != "" && n != "" && !strings.ContainsAny(r, " ?#&") && !strings.Contains(n, "/")
}

// Allows reports whether peer may deliver to name in the front labelled front.
func (c *Conf) Allows(peer, front, name string) bool {
	for _, a := range c.Accepts {
		if a.Peer != peer || (name != "coord" && !a.Drones) {
			continue
		}
		if slices.Contains(a.Fronts, "*") || slices.Contains(a.Fronts, front) {
			return true
		}
	}
	return false
}

// Known reports whether the configuration names peer at all.
func (c *Conf) Known(peer string) bool {
	if _, ok := c.Peers[peer]; ok {
		return true
	}
	for _, a := range c.Accepts {
		if a.Peer == peer {
			return true
		}
	}
	return false
}

// Github is the peer's github transport, if it has one.
func (p *Peer) Github() (Transport, bool) {
	for _, t := range p.Transports {
		if t.Kind == "github" {
			return t, true
		}
	}
	return Transport{}, false
}
