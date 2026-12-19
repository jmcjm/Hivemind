package engine

import (
	"strings"

	"github.com/jmcjm/Hivemind/internal/pytext"
)

// Cell is one character of a screen line read with `herdr pane read --format ansi`, with the
// background colour it was drawn on ("" = the terminal's default) and whether SGR 2 (dim) was on.
type Cell struct {
	R   rune
	BG  string
	Dim bool
}

// ScreenLines splits an ANSI screen into lines of cells. herdr ends its lines with \r\n.
func ScreenLines(ansi string) [][]Cell {
	var out [][]Cell
	for _, l := range pytext.SplitLines(ansi) {
		out = append(out, Cells(l))
	}
	return out
}

// Cells parses one line: SGR sequences set the background and dim state of the characters after
// them; every other escape sequence (cursor moves, OSC titles) is dropped.
func Cells(raw string) []Cell {
	var out []Cell
	bg, dim := "", false
	rs := []rune(raw)
	for i := 0; i < len(rs); {
		if rs[i] != 0x1b {
			out = append(out, Cell{R: rs[i], BG: bg, Dim: dim})
			i++
			continue
		}
		if i+1 >= len(rs) {
			break
		}
		switch rs[i+1] {
		case '[': // CSI: parameters, then a final byte in @..~
			j := i + 2
			for j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e) {
				j++
			}
			if j >= len(rs) {
				return out
			}
			if rs[j] == 'm' {
				bg, dim = sgr(string(rs[i+2:j]), bg, dim)
			}
			i = j + 1
		case ']': // OSC: up to BEL or ESC \
			j := i + 2
			for j < len(rs) && rs[j] != 0x07 && !(rs[j] == 0x1b && j+1 < len(rs) && rs[j+1] == '\\') {
				j++
			}
			switch {
			case j >= len(rs):
				return out
			case rs[j] == 0x07:
				i = j + 1
			default:
				i = j + 2
			}
		default: // a two-character escape
			i += 2
		}
	}
	return out
}

// sgr applies one SGR parameter list to the background and dim state. Colons (ITU T.416
// sub-parameters) count as semicolons; 38 and 48 take their colour arguments with them.
func sgr(params string, bg string, dim bool) (string, bool) {
	if params == "" {
		return "", false
	}
	p := strings.Split(strings.ReplaceAll(params, ":", ";"), ";")
	for k := 0; k < len(p); k++ {
		v := p[k]
		if v == "" {
			v = "0"
		}
		switch {
		case v == "0":
			bg, dim = "", false
		case v == "2":
			dim = true
		case v == "22":
			dim = false
		case v == "49":
			bg = ""
		case v == "38" || v == "48":
			width := 0
			if k+1 < len(p) {
				switch p[k+1] {
				case "2":
					width = 4
				case "5":
					width = 2
				}
			}
			if v == "48" {
				end := min(k+1+width, len(p))
				bg = strings.Join(p[k:end], ";")
			}
			k += width
		case len(v) == 2 && v[0] == '4' && v[1] >= '0' && v[1] <= '7',
			len(v) == 3 && strings.HasPrefix(v, "10") && v[2] >= '0' && v[2] <= '7':
			bg = v
		}
	}
	return bg, dim
}

// Text is the characters of a line of cells.
func Text(cells []Cell) string {
	var b strings.Builder
	for _, c := range cells {
		b.WriteRune(c.R)
	}
	return b.String()
}
