package peers

import (
	"strings"
	"testing"
)

func TestParseTarget(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"coord@stacja", "coord@stacja"},
		{"wms:coord@stacja", "wms:coord@stacja"},
		{"default:coord@stacja", "coord@stacja"},
		{":coord@stacja", "coord@stacja"},
		{"wms:coord@a@stacja", ""}, // the name holds an @
		{"coord", ""},
		{"coord@", ""},
		{"coord@Stacja", ""},
		{"wms:all@stacja", ""},
		{"bad front:coord@stacja", ""},
	} {
		p, err := ParseTarget(c.in)
		got := ""
		if err == nil {
			got = p.Address()
		}
		if got != c.want {
			t.Errorf("ParseTarget(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
}

func TestParseConf(t *testing.T) {
	c, err := ParseConf(`
self teczus
peer stacja  transport=ssh     target=dev@stacja-1-dev
peer stacja  transport=github  repo=jmcjm/schiza  legacy_marker=<!-- coord-fkwt -->   # fallback / history
accept stacja wms,default
accept other * drones
`)
	if err != nil {
		t.Fatal(err)
	}
	s := c.Peers["stacja"]
	if c.Self != "teczus" || len(s.Transports) != 2 || s.Transports[0].Kind != "ssh" || !s.Transports[0].Confidential ||
		s.Transports[1].Confidential || s.Transports[1].Params["legacy_marker"] != "<!-- coord-fkwt -->" {
		t.Fatalf("%+v %+v", c, s)
	}
	for _, a := range []struct {
		peer, front, name string
		ok                bool
	}{
		{"stacja", "wms", "coord", true},
		{"stacja", "default", "coord", true},
		{"stacja", "ops", "coord", false},
		{"stacja", "wms", "kafka", false},
		{"other", "ops", "kafka", true},
		{"nobody", "wms", "coord", false},
	} {
		if got := c.Allows(a.peer, a.front, a.name); got != a.ok {
			t.Errorf("Allows(%s, %s, %s) = %v", a.peer, a.front, a.name, got)
		}
	}
	for _, bad := range []string{
		"peer x transport=ftp target=a",
		"peer x transport=ssh",
		"peer x transport=github repo=noslash",
		"peer x transport=ssh target=a target=b",
		"accept x wms coords",
		"accept x bad/front",
		"selfie x",
		"peer x transport=ssh target=a confidential=maybe",
	} {
		if _, err := ParseConf(bad); err == nil || !strings.Contains(err.Error(), "line 1") {
			t.Errorf("ParseConf(%q) = %v, want an error on line 1", bad, err)
		}
	}
}

func TestScanSecrets(t *testing.T) {
	for _, c := range []struct {
		text string
		hit  bool
	}{
		{"-----BEGIN OPENSSH PRIVATE KEY-----\nabc", true},
		{"key AKIAABCDEFGHIJKLMNOP here", true},
		{"ghp_" + strings.Repeat("x", 36), true},
		{"github_pat_" + strings.Repeat("x", 50), true},
		{"xoxb-123456789012-abc", true},
		{"sk-ant-" + strings.Repeat("a", 30), true},
		{"password = hunter2hunter2", true},
		{"DB_PASSWORD: \"s3cretvalue1\"", true},
		{"https://user:pa55word@example.com/x", true},
		{"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U", true},
		{"the password lives in Secret Manager as db-main", false},
		{"see https://example.com/a:b@c", false},
		{"task-1234, sk-short", false},
	} {
		got := ScanSecrets(Envelope{Subject: "s", Body: c.text}) != ""
		if got != c.hit {
			t.Errorf("ScanSecrets(%q) = %v, want %v", c.text, got, c.hit)
		}
	}
}
