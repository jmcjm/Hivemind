package brief

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Text slots: files under $HIVE_DIR/text/ that a machine sets to change what drones are told,
// without patching hc-hive. Plugins contribute to the same slots (internal/plugin).
const (
	// SlotSystemPrompt is appended to the drone's swarm protocol (its system prompt).
	SlotSystemPrompt = "drone.system_prompt"
	// SlotReportProtocol replaces the reporting-protocol block appended to every brief; {report}
	// in it stands for the path of the drone's report.md.
	SlotReportProtocol = "brief.report_protocol"
	// SlotFooter is appended after the footer of every brief.
	SlotFooter = "brief.footer"
)

// Slot returns the content of $HIVE_DIR/text/<name>.md, without trailing newlines, and whether it
// is there and holds anything but whitespace.
func Slot(hiveDir, name string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(hiveDir, "text", name+".md"))
	if err != nil || strings.TrimSpace(string(b)) == "" {
		return "", false
	}
	return strings.TrimRight(string(b), "\n"), true
}

// ReportProtocol is the block appended to every brief, after a blank line: where the report goes
// and its format. custom (the brief.report_protocol slot) replaces the built-in block.
func ReportProtocol(droneDir, custom string) string {
	report := droneDir + "/report.md"
	if custom != "" {
		return "\n" + strings.ReplaceAll(custom, "{report}", report) + "\n"
	}
	return "\n---\n## Reporting protocol (mandatory)\nWhen the task is finished, WRITE a report to `" + report + "`:\n" + `
    STATUS: DONE | BLOCKED | FAILED
    ## Result
    <concise: what you did, what you found out>
    ## Files
    <changed/created paths, or "none">
    ## Issues
    <what went wrong, what you need, or "none">
`
}

// Extra is what plugins add after the reporting protocol, each text after a blank line; {report}
// in them stands for the path of the drone's report.md. "" without any.
func Extra(droneDir string, texts []string) string {
	s := ""
	for _, t := range texts {
		s += "\n" + strings.ReplaceAll(t, "{report}", droneDir+"/report.md") + "\n"
	}
	return s
}

// Footer closes every brief; extra (the brief.footer slot) follows after a blank line.
func Footer(extra string) string {
	s := `
The report is the only channel to the coordinator — nobody reads your terminal.
Without a written report the task counts as not done.
If you get stuck or need something: write a report with STATUS: BLOCKED and describe what you need.
`
	if extra != "" {
		s += "\n" + extra + "\n"
	}
	return s
}

var contextRE = regexp.MustCompile(`(?im)^[\t\n\v\f\r >*-]*Context:[\t\v\f\r ]*(large|off|[0-9]+[km]?)[\t\v\f\r ]*$`)

// ContextLine finds a brief's 'Context: large|off|<N>' line and returns its value as written.
// Only a line with such a value counts: 'Context: we moved the API last week' is prose.
func ContextLine(brief []byte) (string, bool) {
	for _, l := range strings.Split(string(brief), "\n") {
		if m := contextRE.FindStringSubmatch(l); m != nil {
			return m[1], true
		}
	}
	return "", false
}

// CtxTokens is a context limit as hc-hive stores it: "off", or a token count from 600000, 600k or 1m.
func CtxTokens(v string) (string, bool) {
	v = strings.ToLower(v)
	if v == "off" {
		return "off", true
	}
	mult := int64(1)
	switch {
	case strings.HasSuffix(v, "k"):
		mult, v = 1000, strings.TrimSuffix(v, "k")
	case strings.HasSuffix(v, "m"):
		mult, v = 1000000, strings.TrimSuffix(v, "m")
	}
	if v == "" || strings.Trim(v, "0123456789") != "" {
		return "", false
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return "", false
	}
	return strconv.FormatInt(n*mult, 10), true
}

// ContextLimit is the limit a brief's Context line sets: "off" for large or off, a token count,
// "" without a line. ok is false for a value that is no limit.
func ContextLimit(brief []byte) (limit, written string, ok bool) {
	line, found := ContextLine(brief)
	if !found {
		return "", "", true
	}
	if strings.EqualFold(line, "large") {
		return "off", line, true
	}
	t, ok := CtxTokens(line)
	return t, line, ok
}

var titleRE = regexp.MustCompile(`^#+[ \t]`)

// Title is the brief's first heading, else its first non-blank line; at most 120 characters.
func Title(brief []byte) string {
	lines := strings.Split(string(brief), "\n")
	t := ""
	for _, l := range lines {
		if titleRE.MatchString(l) {
			t = strings.TrimLeft(strings.TrimLeft(l, "#"), " \t")
			break
		}
	}
	if t == "" {
		for _, l := range lines {
			if strings.TrimSpace(l) != "" {
				t = l
				break
			}
		}
	}
	if r := []rune(t); len(r) > 120 {
		t = string(r[:120])
	}
	return t
}

var statusRE = regexp.MustCompile(`(?m)^STATUS:[ \t]*([A-Z]+)`)

// ReportStatus is what a report claims: the word after its first ^STATUS: line, "" without one.
func ReportStatus(report []byte) string {
	if m := statusRE.FindSubmatch(report); m != nil {
		return string(m[1])
	}
	return ""
}
