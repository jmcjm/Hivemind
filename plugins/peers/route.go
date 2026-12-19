package peers

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
)

// The front route: `hive coord --remote peer:<name>` makes the coordinator of a front the one of
// the same front on machine <name>, reached through this plugin's transports, outbox and log
// instead of the legacy `ssh <host> hive send coord`. Every letter for that coordinator (from
// drones too: they are the remote coordinator's own swarm) travels as an envelope from
// <front>:<sender>@<this machine>. The peer needs an accept line for the front. The legacy route
// (--remote <ssh-host>) and its receiving side stay as they are.

func init() { mail.PeerRoute = route }

func route(ctx context.Context, cfg *config.Config, h herdr.Client, f paths.Front, peer string, m mail.Message) error {
	if !slices.Contains(plugin.Names(cfg), Name) {
		return errors.New("the peers plugin is not enabled (HIVE_PLUGINS)")
	}
	p, err := Open(&plugin.CoreHost{Cfg: cfg, Herdr: h})
	if err != nil {
		return err
	}
	to := Party{Machine: peer, Front: f.Label(), Name: "coord"}
	e := p.NewEnvelope(f.Label(), to, m.Subject, m.Body)
	e.From.Name = senderName(m.From)
	if strings.TrimSpace(e.Subject) == "" {
		e.Subject = "(no subject)"
	}
	_, _, err = p.Send(ctx, e, "")
	if err != nil && !IsRefusal(err) {
		return nil // queued: the outbox carries it from here
	}
	return err
}

// senderName is a letter's sender as an envelope party name: what a peer address cannot hold
// (a front prefix, an @host of an earlier forward) becomes '_'.
func senderName(from string) string {
	if from == "" {
		return "coord"
	}
	s := strings.Map(func(r rune) rune {
		if strings.ContainsRune("/:@ \t\n\x00", r) {
			return '_'
		}
		return r
	}, from)
	s = strings.TrimLeft(s, ".")
	if !validName(s) {
		return "coord"
	}
	return s
}
