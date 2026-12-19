package clickup

import "testing"

// The expected values are what the bash version's jq filter answered for the same input.
func TestDecisionPresent(t *testing.T) {
	const h = "## Coordinator's addition (2026-01-02)"
	cases := []struct {
		md   string // the description, without the here-string's newline
		want bool
	}{
		{"", false},
		{h + "\n\nA", true},
		{h + "\n\nA\n\n## Next\nx", true},
		{h + "\n\nA\n\n# Top\nx", true},
		{h + "\n\nA\n\n### Sub\nx", false},
		{h + "\n\nA more", false},
		{h + "\n\nAB", false},
		{h + "\n\nA\nmore", false},
		{h, false},
		{"x" + h + "\n\nA", false},
		{"pre\n" + h + " \t\n\nA", true},
		{h + "\n\nB\n\n" + h + "\n\nA", true},
		{h + "\nA\n## x", true},
		{h + "\nA\n##x", false},
		{h + "\nA ## x", false},
		{"## Coordinator's addition (today)\n\nA", false},
		{h + "\n" + h + "\nA", false},
		{h + "\n\nA\u00a0\n", true},
		{h + "\n\nA\n\u00a0## x", false},
	}
	for _, c := range cases {
		if got := decisionPresent(c.md+"\n", "A"); got != c.want {
			t.Errorf("decisionPresent(%q, \"A\") = %v, want %v", c.md, got, c.want)
		}
	}
}
