package install

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// An install, a second one that changes nothing, an update that keeps the previous binary and the
// user's panel edits, and a rollback from hc-hive.prev.
func TestHCInstall(t *testing.T) {
	b := newBox(t)
	b.script("hc", "echo hc 0.1.9")
	app := filepath.Join(b.home, ".config", "herdr-app", "mods", "hive")
	if err := os.MkdirAll(filepath.Dir(app), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", b.bin+":/usr/bin:/bin")
	t.Setenv("HERDR_APP_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	put := func(path, text string) {
		t.Helper()
		if err := tmpfile.Write(path, ".t", []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const bashHead, zshHead = "# bash completion V2 for hc-hive  -*-\n", "#compdef hc-hive\n# zsh completion for hc-hive  -*-\n"
	version, zsh := "one", "no-such-zsh"
	install := func(exe string) error {
		b.out.Reset()
		b.err.Reset()
		return RunHC(t.Context(), Options{Home: b.home, Exe: exe, Zsh: zsh, Out: &b.out, Err: &b.err,
			Completion: map[string][]byte{"bash": []byte(bashHead + version), "zsh": []byte(zshHead + version)}})
	}
	run := func(exe string) {
		t.Helper()
		if err := install(exe); err != nil {
			t.Fatalf("%v\n%s", err, b.err.String())
		}
	}
	want := func(rel, text string) {
		t.Helper()
		if got := b.read(rel); got != text {
			t.Errorf("%s is %q, want %q", rel, got, text)
		}
	}
	const bin, prev = ".local/bin/hc-hive", ".local/bin/hc-hive.prev"
	const bashFile, zshFile = ".local/share/bash-completion/completions/hc-hive", ".local/share/zsh/site-functions/_hc-hive"
	const omzFile = ".oh-my-zsh/custom/completions/_hc-hive"

	put(b.hive, "one")
	run(b.hive)
	want(bin, "one")
	want(zshFile, zshHead+"one")
	if !strings.Contains(b.err.String(), "hc 0.1.9 is older than") {
		t.Errorf("no word about the old hc:\n%s", b.err.String())
	}
	if !isDir(filepath.Join(b.home, ".hc-hive")) || isDir(filepath.Join(b.home, ".herdr-hive")) {
		t.Error("the machine's files belong in ~/.hc-hive, and nowhere else")
	}
	first := b.snapshot()
	run(b.hive)
	second := b.snapshot()
	if len(first) != len(second) {
		t.Errorf("a second install left %d files, the first %d", len(second), len(first))
	}
	for f, s := range first {
		if second[f] != s {
			t.Errorf("a second install changed %s", f)
		}
	}

	// The next version: README.md is as the last one installed it, main.js has the user's edit.
	shipped := b.read(".config/herdr-app/mods/hive/README.md")
	record := filepath.Join(app, panelRecord)
	put(filepath.Join(app, "README.md"), "older\n")
	put(record, "0000  main.js\n"+fmt.Sprintf("%x  README.md\n", sha256.Sum256([]byte("older\n"))))
	put(filepath.Join(app, "main.js"), "mine\n")
	// An install killed halfway left its temporary files.
	orphans := []string{".local/bin/.hc-hive.new-1", ".local/bin/.hc-hive.prev.new-1"}
	for _, f := range orphans {
		put(filepath.Join(b.home, f), "half")
	}
	put(b.hive, "two")
	version = "two"
	run(b.hive)
	for _, f := range orphans {
		if _, err := os.Lstat(filepath.Join(b.home, f)); err == nil {
			t.Errorf("%s of a killed install is still there", f)
		}
	}
	want(bashFile, bashHead+"two")
	want(zshFile, zshHead+"two")
	want(bin, "two")
	want(prev, "one")
	want(".config/herdr-app/mods/hive/README.md", shipped)
	want(".config/herdr-app/mods/hive/main.js", "mine\n")
	if !strings.Contains(b.err.String(), "main.js is not as hc-hive installed it") {
		t.Errorf("no word about the edited panel file:\n%s", b.err.String())
	}

	run(filepath.Join(b.home, prev))
	want(bin, "one")
	want(prev, "two")

	// Completion files that are the user's own: a script, a dotfile manager's symlink, the copy in
	// oh-my-zsh. The generated one beside them still follows the version.
	put(filepath.Join(b.home, bashFile), "# my own\n")
	dotfile := filepath.Join(b.home, "dotfiles", "_hc-hive")
	for _, d := range []string{filepath.Dir(dotfile), filepath.Dir(filepath.Join(b.home, omzFile))} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	put(dotfile, zshHead+"managed")
	link := func(target, rel string) {
		t.Helper()
		os.Remove(filepath.Join(b.home, rel))
		if err := os.Symlink(target, filepath.Join(b.home, rel)); err != nil {
			t.Fatal(err)
		}
	}
	link(dotfile, zshFile)
	put(filepath.Join(b.home, omzFile), "# mine too\n")
	b.script("zsh", "exit 0") // no fpath to tell: the oh-my-zsh copy is written
	zsh = filepath.Join(b.bin, "zsh")
	// The installed binary is a symlink to a build that changes later, as a developer has it.
	build := filepath.Join(b.home, "build")
	put(build, "dev")
	link(build, bin)
	put(b.hive, "three")
	version = "three"
	run(b.hive)
	put(build, "rebuilt")
	want(bin, "three")
	want(prev, "dev")
	want(bashFile, "# my own\n")
	want(omzFile, "# mine too\n")
	if got, _ := os.Readlink(filepath.Join(b.home, zshFile)); got != dotfile {
		t.Errorf("the symlink %s is gone", zshFile)
	}
	want("dotfiles/_hc-hive", zshHead+"managed")
	for _, f := range []string{bashFile, zshFile, omzFile} {
		if strings.Count(b.err.String(), f+" is not a script hc-hive generated") != 1 {
			t.Errorf("not one word about %s:\n%s", f, b.err.String())
		}
	}

	// The previous binary is kept before the swap: when it cannot be, nothing is replaced.
	if err := os.Remove(filepath.Join(b.home, prev)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(b.home, prev, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	put(b.hive, "four")
	if err := install(b.hive); err == nil {
		t.Error("an install that cannot keep the previous binary went on")
	}
	want(bin, "three")
}
