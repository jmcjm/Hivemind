package shquote

import (
	"os/exec"
	"testing"
)

// The cases bash's printf %q treats differently from plain backslash quoting. Each is checked
// against the expected text and, where bash is installed, against bash itself.
func TestQuote(t *testing.T) {
	cases := map[string]string{
		"":                 "''",
		"plain/a.b_c-d%+@": "plain/a.b_c-d%+@",
		"a b":              `a\ b`,
		"it's":             `it\'s`,
		`"\`:               `\"\\`,
		"$x`!":             "\\$x\\`\\!",
		"*?[]|&;()<>{}^":   `\*\?\[\]\|\&\;\(\)\<\>\{\}\^`,
		",a,b":             `\,a\,b`,
		"=a=b":             "=a=b",
		"~a":               `\~a`,
		"a~b":              "a~b",
		"a:~b=~c":          `a:\~b=\~c`,
		"#a#b":             `\#a#b`,
		"zażółć é~":        `zażółć\ é~`,
		"\u200b-a":         "\u200b-a",
		"a\tb":             `$'a\tb'`,
		"a b\nc":           `$'a b\nc'`,
		"it's\n":           `$'it\'s\n'`,
		"\\\n":             `$'\\\n'`,
		"\a\b\v\f\r":       `$'\a\b\v\f\r'`,
		"\x1b[1m":          `$'\E[1m'`,
		"\x01\x02\x0e\x1f": `$'\001\002\016\037'`,
		"a\x7fb":           `$'a\177b'`,
		"\u0085x":          `$'\302\205x'`,
		"\xffé\n":          `$'\377é\n'`,
	}
	bash, _ := exec.LookPath("bash")
	for in, want := range cases {
		if got := Quote(in); got != want {
			t.Errorf("Quote(%q) = %q, want %q", in, got, want)
		}
		if bash == "" {
			continue
		}
		cmd := exec.Command(bash, "-c", `printf %q "$1"`, "-", in)
		cmd.Env = []string{"LC_ALL=C.UTF-8"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("bash: %v", err)
		}
		if string(out) != want {
			t.Errorf("bash printf %%q %q = %q, the table says %q", in, out, want)
		}
	}
}
