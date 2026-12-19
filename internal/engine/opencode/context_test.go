package opencode

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/jmcjm/Hivemind/internal/drone"
)

// The context size of an opencode drone: what its last turn end recorded, else the last assistant
// message of the session's export (testdata/session-export.json is opencode 2.5.1's, captured
// live; its session total of 2400 input tokens must not be what is read).
func TestContextTokens(t *testing.T) {
	bin := t.TempDir()
	gobin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if out, err := exec.Command(gobin, "build", "-o", filepath.Join(bin, "opencode"), "../../../tests/fakes/opencode").CombinedOutput(); err != nil {
		t.Fatalf("building the stand-in opencode: %s\n%s", err, out)
	}
	t.Setenv("PATH", bin)
	export, _ := filepath.Abs("testdata/session-export.json")

	rows := []struct {
		name, sidecar, export string
		sid                   string
		want                  int
		fails                 bool
	}{
		{name: "recorded at the last turn end", sidecar: `{"tokens":51234,"at":1797640934}`, sid: "ses_x", want: 51234},
		{name: "nothing recorded: the session export", export: export, sid: "ses_x", want: 1200},
		{name: "a sidecar without tokens: the session export", sidecar: `{"at":1}`, export: export, sid: "ses_x", want: 1200},
		{name: "no session to export", sid: "", fails: true},
		{name: "the export fails", sid: "ses_x", fails: true},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, "meta.json"), []byte(`{"name":"oc1","engine":"opencode","session_id":"`+r.sid+`"}`), 0o644)
			if r.sidecar != "" {
				os.WriteFile(filepath.Join(dir, ContextFile), []byte(r.sidecar+"\n"), 0o644)
			}
			t.Setenv("FAKE_OPENCODE_EXPORT", r.export)
			m, err := drone.LoadMeta(filepath.Join(dir, "meta.json"))
			if err != nil {
				t.Fatal(err)
			}
			got, err := Engine{}.ContextTokens(context.Background(), m)
			if (err != nil) != r.fails || got != r.want {
				t.Errorf("ContextTokens = %d, %v; want %d, fails %v", got, err, r.want, r.fails)
			}
		})
	}
}
