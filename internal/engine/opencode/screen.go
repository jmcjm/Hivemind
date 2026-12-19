package opencode

import (
	"regexp"
	"strings"

	"github.com/jmcjm/Hivemind/internal/engine"
)

// PromptPending is the text a human left in opencode's input box; "" when the box is empty, shows
// only its placeholder, or is not on the screen at all.
//
// The input is a box of '┃' rows closed by a '╹▀▀▀' line. Its last row is the status row (agent
// and model: "Build auto · <model> <provider>"); the rows above it hold the text, one row per
// line. On the home screen an empty box shows a placeholder, 'Ask anything… "<example>"', which is
// not the human's. In shell mode ('!') the status row reads "Shell" and even an empty box counts:
// a message typed there would run as a command. A wide terminal draws a sidebar on the same rows,
// so a row's text ends where the box's background ends (and, for a theme whose box has no
// background, at a gap of 8 spaces). History above the box holds '┃' rows too (user messages):
// only the rows directly above the last '╹' line are the input. A question from the question
// tool replaces the box with its own '┃' panel and no '╹' line: nothing to read there.
func (Engine) PromptPending(ansi string) string {
	rows := engine.ScreenLines(ansi)
	plain := make([]string, len(rows))
	end := -1
	for i, r := range rows {
		plain[i] = strings.TrimLeft(engine.Text(r), " ")
		if strings.HasPrefix(plain[i], "╹") {
			end = i
		}
	}
	if end < 0 {
		return ""
	}
	var box []int
	for i := end - 1; i >= 0 && strings.HasPrefix(plain[i], "┃"); i-- {
		box = append([]int{i}, box...)
	}
	if len(box) < 2 {
		return ""
	}
	status := boxRow(rows[box[len(box)-1]])
	var parts []string
	for _, i := range box[:len(box)-1] {
		if t := boxRow(rows[i]); t != "" {
			parts = append(parts, t)
		}
	}
	text := strings.Join(parts, " ")
	if placeholderRE.MatchString(text) {
		text = ""
	}
	if status == "Shell" {
		text = strings.TrimSpace("[shell mode] " + text)
	}
	return text
}

// ClearKeys empties one line of the input box: to the line's end, delete back to its start, then
// join it to the line above. On an empty box the backspace leaves shell mode, and does nothing
// otherwise. (ctrl+c would clear the box in one go, but on an empty one it quits opencode.)
func (Engine) ClearKeys() []string { return []string{"ctrl+e", "ctrl+u", "backspace"} }

var (
	placeholderRE = regexp.MustCompile(`^(Ask anything|Run a command)(…|\.\.\.)`)
	gapRE         = regexp.MustCompile(` {8,}`)
)

// boxRow is the text of one '┃' row: the characters after the bar drawn on the box's background,
// cut at a gap of 8 spaces.
func boxRow(row []engine.Cell) string {
	k := -1
	for j, c := range row {
		if c.R == '┃' {
			k = j
			break
		}
	}
	if k < 0 || k+1 >= len(row) {
		return ""
	}
	rest := row[k+1:]
	bg := rest[0].BG
	var b strings.Builder
	for _, c := range rest {
		if c.BG != bg {
			break
		}
		b.WriteRune(c.R)
	}
	text := strings.Trim(b.String(), " ")
	if loc := gapRE.FindStringIndex(text); loc != nil {
		text = text[:loc[0]]
	}
	return strings.TrimSpace(text)
}

// Dialog classifies a plain screen of an opencode drone. No trust, consent or resume dialog
// exists, and under --auto no permission dialog either. What remains is the question tool's
// panel: Launch denies the tool to drones, but should the panel ever show, it is a real question
// for the coordinator, and Enter would pick the preselected first option. hive never answers it.
func (Engine) Dialog(screen string) engine.Dialog {
	if strings.Contains(screen, "enter submit") && strings.Contains(screen, "esc dismiss") {
		return engine.Dialog{Kind: engine.Question}
	}
	return engine.Dialog{Kind: engine.None}
}
