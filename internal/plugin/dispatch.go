package plugin

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Verdict is what the brief gates of all enabled plugins together decided.
type Verdict struct {
	// Refusal is the reason the brief is not installed, "" when it passed.
	Refusal string
	// Warnings are printed and the brief is installed.
	Warnings []string
	// Meta holds the keys to write into the drone's meta.json once the brief is installed, in
	// the order the gates gave them.
	Meta [][2]string
	// ReportProtocol holds the texts to append after the brief's reporting protocol.
	ReportProtocol []string
}

// coreKeys are the meta.json keys hive itself writes and reads: where the drone lives, what it
// runs, its session and its context limit. A plugin never sets them: a gate reply naming pane_id
// would send every later say, task and kill of the drone to another pane.
var coreKeys = map[string]bool{
	"name": true, "pane_id": true, "session_id": true, "transcript_path": true, "cwd": true,
	"account": true, "tmp": true, "tab_id": true, "home_workspace_id": true, "workspace_id": true,
	"adopted": true, "engine": true, "model": true, "effort": true, "ctx_limit": true,
}

// CoreKey reports whether meta.json key k is hive's own.
func CoreKey(k string) bool { return coreKeys[k] }

// skipped: HIVE_SKIP_GATES names plugins whose gate is passed over (comma separated), for a
// coordinator who has to task a drone while a plugin is broken.
func (r *Registry) skipped(name string) bool {
	for _, n := range strings.FieldsFunc(r.cfg.String("HIVE_SKIP_GATES", ""), func(c rune) bool { return c == ',' || c == ' ' }) {
		if n == name {
			return true
		}
	}
	return false
}

// mayGate reports whether a plugin that did not load could be a gate: it is unless the last
// manifest it gave (the cache) says otherwise. A gate that cannot run must not let briefs through
// unchecked.
func (r *Registry) mayGate(name string) bool {
	b, err := os.ReadFile(r.cacheFile(name))
	if err != nil {
		return true
	}
	var c cacheEntry
	if json.Unmarshal(b, &c) != nil {
		return true
	}
	return c.Manifest.Has(hiveplugin.CapGate)
}

// Gate runs the brief check of every enabled plugin that declares one, in HIVE_PLUGINS order.
// The first refusal ends it. A check that fails (crash, timeout, unreadable reply) refuses the
// brief unless the plugin's manifest says gate_failure "warn"; a plugin that did not load refuses
// it when it may be a gate.
func (r *Registry) Gate(ctx context.Context, in BriefIn) Verdict {
	var v Verdict
	if r == nil {
		return v
	}
	in.Protocol = hiveplugin.Protocol
	for _, p := range r.Problems() {
		if r.skipped(p.Name) || !r.mayGate(p.Name) {
			continue
		}
		v.Refusal = fmt.Sprintf("plugin %s did not load, and it may be a brief gate: %v — fix it, or task without its gate: HIVE_SKIP_GATES=%s", p.Name, p.Err, p.Name)
		return v
	}
	for _, p := range r.Plugins() {
		g, ok := p.(BriefGate)
		m := p.Manifest()
		if !ok || !m.Has(hiveplugin.CapGate) || r.skipped(p.Name()) {
			continue
		}
		out, err := g.CheckBrief(ctx, r.host, in)
		if err == nil {
			switch out.Verdict {
			case hiveplugin.VerdictPass, hiveplugin.VerdictWarn, hiveplugin.VerdictRefuse:
			default:
				err = fmt.Errorf("%s brief-check: verdict %q is none of pass, warn, refuse", p.Name(), out.Verdict)
			}
		}
		if err != nil {
			if m.GateFailure == "warn" {
				v.Warnings = append(v.Warnings, fmt.Sprintf("plugin %s did not check the brief: %v", p.Name(), err))
				continue
			}
			v.Refusal = fmt.Sprintf("plugin %s could not check the brief: %v (HIVE_SKIP_GATES=%s tasks without it)", p.Name(), err, p.Name())
			return v
		}
		msg := strings.TrimSpace(out.Message)
		switch out.Verdict {
		case hiveplugin.VerdictRefuse:
			if msg == "" {
				msg = "by plugin " + p.Name()
			}
			v.Refusal = msg
			return v
		case hiveplugin.VerdictWarn:
			if msg != "" {
				v.Warnings = append(v.Warnings, msg)
			}
		}
		keys := make([]string, 0, len(out.Meta))
		for k := range out.Meta {
			if CoreKey(k) {
				v.Warnings = append(v.Warnings, fmt.Sprintf("plugin %s: meta key %s belongs to hive — ignored", p.Name(), k))
				continue
			}
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			v.Meta = append(v.Meta, [2]string{k, out.Meta[k]})
		}
		if t := strings.Trim(out.ReportProtocol, "\n"); t != "" {
			v.ReportProtocol = append(v.ReportProtocol, t)
		}
	}
	return v
}

// Emit hands ev to every enabled plugin that wants it, all at once, and returns their notes in
// HIVE_PLUGINS order. A plugin that fails is reported on warn (nil: not at all); it never stops
// what the event reports.
func (r *Registry) Emit(ctx context.Context, ev Event, warn io.Writer) []string {
	if r == nil {
		return nil
	}
	ev.Protocol = hiveplugin.Protocol
	var sinks []Plugin
	for _, p := range r.Plugins() {
		if _, ok := p.(EventSink); ok && p.Manifest().Wants(ev.Event) {
			sinks = append(sinks, p)
		}
	}
	if len(sinks) == 0 {
		return nil
	}
	notes := make([]string, len(sinks))
	warnings := make([]string, len(sinks))
	errs := make([]error, len(sinks))
	var wg sync.WaitGroup
	for i, p := range sinks {
		wg.Go(func() {
			out, err := p.(EventSink).Handle(ctx, r.host, ev)
			notes[i], warnings[i], errs[i] = strings.Join(strings.Fields(out.Note), " "), strings.TrimRight(out.Warning, "\n"), err
		})
	}
	wg.Wait()
	var out []string
	for i, p := range sinks {
		if errs[i] != nil {
			if warn != nil {
				fmt.Fprintf(warn, "hive: plugin %s: event %s: %v\n", p.Name(), ev.Event, errs[i])
			}
			continue
		}
		if warn != nil && strings.TrimSpace(warnings[i]) != "" {
			for _, l := range strings.Split(warnings[i], "\n") {
				fmt.Fprintf(warn, "hive: plugin %s: %s\n", p.Name(), l)
			}
		}
		if notes[i] != "" {
			out = append(out, notes[i])
		}
	}
	return out
}

// Text is what the enabled plugins contribute to slot tc.Slot, each text without its trailing
// newlines, in HIVE_PLUGINS order. A plugin that fails contributes nothing.
func (r *Registry) Text(ctx context.Context, tc TextCtx) []string {
	if r == nil {
		return nil
	}
	tc.Protocol = hiveplugin.Protocol
	var out []string
	for _, p := range r.Plugins() {
		s, ok := p.(TextSource)
		if !ok || !p.Manifest().Fills(tc.Slot) {
			continue
		}
		t, err := s.Text(ctx, r.host, tc)
		if err != nil {
			continue
		}
		if t = strings.TrimRight(t, "\n"); strings.TrimSpace(t) != "" {
			out = append(out, t)
		}
	}
	return out
}

// Slot is a text slot as a consumer uses it: the site's file $HIVE_DIR/text/<slot>.md, then the
// plugins' texts, joined by blank lines; "" when nothing is there. The core text the slot extends
// stays with the consumer.
func (r *Registry) Slot(ctx context.Context, hiveDir string, tc TextCtx) string {
	var parts []string
	if b, err := os.ReadFile(hiveDir + "/text/" + tc.Slot + ".md"); err == nil && strings.TrimSpace(string(b)) != "" {
		parts = append(parts, strings.TrimRight(string(b), "\n"))
	}
	parts = append(parts, r.Text(ctx, tc)...)
	return strings.Join(parts, "\n\n")
}
