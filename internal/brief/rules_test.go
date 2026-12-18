package brief

import (
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testdata/expand-bash.json holds what the bash hive's rules_expand did with each brief: the
// upstream expander and the fkwt variant (the 'Granice:' vocabulary its hive.patch added). The Go
// expander must give the same exit, messages and expanded brief.
type expandCase struct {
	Name    string            `json:"name"`
	Variant string            `json:"variant"`
	Rules   map[string]string `json:"rules"`
	Brief   string            `json:"brief"`
	RC      int               `json:"rc"`
	Stdout  string            `json:"stdout"`
	Stderr  string            `json:"stderr"`
	Result  string            `json:"result"`
}

// fkwt is the vocabulary a machine sets in hive.conf to get the fkwt behaviour.
var fkwt = Vocabulary{
	Keywords: []Keyword{{"Rules", "Boundaries (absolute)"}, {"Granice", "Granice (bezwzględne)"}},
	Prefixes: []string{"granice-", ""},
	Common:   []string{"granice-wspolne", "common"},
}

func TestExpandMatchesBash(t *testing.T) {
	data, err := os.ReadFile("testdata/expand-bash.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []expandCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Variant+"/"+c.Name, func(t *testing.T) {
			dir := t.TempDir()
			for f, s := range c.Rules {
				os.WriteFile(filepath.Join(dir, f), []byte(s), 0o644)
			}
			v := DefaultVocabulary
			if c.Variant == "fkwt" {
				v = fkwt
			}
			out, files, err := v.Expand([]byte(c.Brief), dir)
			var refused *RefusedError
			switch c.RC {
			case 0:
				if err != nil {
					t.Fatalf("error %v, bash expanded it", err)
				}
				var names []string
				for _, f := range files {
					names = append(names, filepath.Base(f))
				}
				stdout := ""
				if len(names) > 0 {
					stdout = strings.Join(names, " ") + "\n"
				}
				if stdout != c.Stdout {
					t.Errorf("blocks %q, bash %q", stdout, c.Stdout)
				}
				if string(out) != c.Result && !(files == nil && string(out) == c.Brief) {
					t.Errorf("brief:\n%q\nbash:\n%q", out, c.Result)
				}
			case 3:
				if !errors.Is(err, ErrNoBoundaries) {
					t.Errorf("error %v, bash: no boundaries", err)
				}
			case 4:
				if !errors.As(err, &refused) {
					t.Fatalf("error %v, bash refused: %s", err, c.Stderr)
				}
				if got := strings.ReplaceAll(refused.Msg, dir, "{rules}") + "\n"; got != c.Stderr {
					t.Errorf("refusal %q, bash %q", got, c.Stderr)
				}
			}
		})
	}
}
