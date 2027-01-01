package config

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDefaultsAreValid(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Extras.Flatten || c.Mode != "move" || c.Quarantine.Days != 14 || c.Layout.MaxPerformers != 3 {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestParseOverlaysDefaults(t *testing.T) {
	c, err := Parse([]byte(`
mode: copy
source:
  server: {kind: cove, url: http://src:5073}
  paths: {/data: /srv/videos}
layout:
  brands: [Brand]
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != "copy" || c.Source.Server.Kind != "cove" || c.Destination.Server.Kind != "stash" {
		t.Fatalf("overlay: %+v", c)
	}
	if c.Source.Paths["/data"] != "/srv/videos" || c.Layout.Brands[0] != "Brand" {
		t.Fatalf("overlay: %+v", c)
	}
	if c.Layout.CodeMaxLen != 16 || c.Source.SSH.Port != 22 {
		t.Fatalf("defaults lost: %+v", c)
	}
}

func TestParseRejects(t *testing.T) {
	for name, in := range map[string]string{
		"unknown key":     "moed: copy\n",
		"bad mode":        "mode: mirror\n",
		"bad kind":        "source: {server: {kind: plex}}\n",
		"relative path":   "source: {paths: {data: /x}}\n",
		"negative days":   "quarantine: {days: -1}\n",
		"one quarantine":  "source: {ssh: {host: nas}}\ndestination: {ssh: {host: nas}}\nquarantine: {dir: /q, destination_dir: /q/}\n",
		"bad oshash":      "exclude_files: [scene.mp4]\n",
		"ignore relative": "ignore: {paths: [_quarantine]}\n",
	} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestMCPAllow(t *testing.T) {
	if got := Default().MCP.Allow; len(got) != 0 {
		t.Errorf("allowed by default: %v", got)
	}
	cfg, err := Parse([]byte("mcp: {allow: [list, run, rename, library, restore]}"))
	if err != nil || !slices.Equal(cfg.MCP.Allow, MCPGroups) {
		t.Errorf("%v %v", cfg, err)
	}
	for _, bad := range []string{"mcp: {allow: [purge]}", "mcp: {allow: [Run]}", "mcp: {allow: ['']}"} {
		if _, err := Parse([]byte(bad)); !errors.Is(err, ErrMCPAllow) || strings.Contains(err.Error(), "purge") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestCredentialsOrder(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "pw")
	if err := os.WriteFile(f, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APOGRAPH_TEST_KEY", "from-env")

	got, err := Server{APIKey: "plain", APIKeyEnv: "APOGRAPH_TEST_KEY"}.Credentials()
	if err != nil || got.APIKey != "plain" {
		t.Fatalf("plain first: %+v %v", got, err)
	}
	got, err = Server{APIKeyEnv: "APOGRAPH_TEST_KEY", PasswordFile: f}.Credentials()
	if err != nil || got.APIKey != "from-env" || got.Password != "from-file" {
		t.Fatalf("env and file: %+v %v", got, err)
	}
	if _, err := (Server{PasswordFile: filepath.Join(dir, "missing")}).Credentials(); err == nil {
		t.Fatal("missing file accepted")
	}
}

type fakePrompter map[string]string

func (f fakePrompter) Prompt(label string, _ bool) (string, error) { return f[label], nil }

func TestComplete(t *testing.T) {
	p := fakePrompter{"source username": "u", "source password": "p"}
	var c Credentials
	if err := c.Complete("source", nil); err != nil || c != (Credentials{}) {
		t.Fatalf("a server without auth must not need a prompt: %+v %v", c, err)
	}
	if err := c.AskLogin("source", nil); !errors.Is(err, ErrNoCredentials) {
		t.Fatalf("a login without a prompter: %v", err)
	}
	if err := c.AskLogin("source", p); err != nil || c.Username != "u" || c.Password != "p" {
		t.Fatalf("login prompted: %+v %v", c, err)
	}
	c = Credentials{Username: "u"}
	if err := c.Complete("source", nil); !errors.Is(err, ErrNoCredentials) {
		t.Fatalf("a password without a prompter: %v", err)
	}
	if err := c.Complete("source", p); err != nil || c.Password != "p" {
		t.Fatalf("password for a username: %+v %v", c, err)
	}
}

func TestJournalDefault(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/state")
	c, err := Parse(nil)
	if err != nil || c.Journal != filepath.FromSlash("/state/apograph/journal") {
		t.Fatalf("%q %v", c.Journal, err)
	}
}

func TestListBesideConfig(t *testing.T) {
	dir := t.TempDir()
	p, elsewhere := filepath.Join(dir, "config.yaml"), filepath.Join(t.TempDir(), "list.yaml")
	for in, want := range map[string]string{
		"":                          filepath.Join(dir, "list.yaml"),
		"list: lists/rig.yaml\n":    filepath.Join(dir, "lists", "rig.yaml"),
		"list: " + elsewhere + "\n": elsewhere,
		"list: \"\"\n":              "",
	} {
		if err := os.WriteFile(p, []byte(in), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load(p)
		if err != nil || c.List != want {
			t.Errorf("%q: %q %v, want %q", in, c.List, err, want)
		}
	}
}

func TestCopyTarget(t *testing.T) {
	c := Default()
	c.Destination.SSH.Host, c.Destination.SSH.Port = "nas.example.test", 2222
	if h, p := c.CopyTarget(); h != "nas.example.test" || p != 2222 {
		t.Fatal(h, p)
	}
	c.Destination.SSH.Direct = "10.0.0.2"
	if h, p := c.CopyTarget(); h != "10.0.0.2" || p != 2222 {
		t.Fatal(h, p)
	}
	c.Destination.SSH.Direct = "10.0.0.2:22"
	if h, p := c.CopyTarget(); h != "10.0.0.2" || p != 22 {
		t.Fatal(h, p)
	}
}

func TestExcludeGendersNormalized(t *testing.T) {
	if _, err := Parse([]byte("layout: {exclude_genders: [Robot]}\n")); err == nil {
		t.Error("an unknown gender passed")
	}
	if c, err := Parse([]byte("layout: {exclude_genders: [male, Transgender Female]}\n")); err != nil || strings.Join(c.Layout.ExcludeGenders, ",") != "MALE,TRANSGENDER_FEMALE" {
		t.Errorf("%v %v", c, err)
	}
}

func TestCopyLimit(t *testing.T) {
	for in, want := range map[string]int64{"": 0, "2048": 2048, "80M": 80 << 20, "1.5g": 3 << 29, "100k": 100 << 10} {
		if got, err := (Copy{BWLimit: in}).Limit(); err != nil || got != want {
			t.Errorf("%q: %d %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"M", "fast", "-5M", "0", "10", "80MB", "NaN", "InfG"} {
		if _, err := Parse([]byte("copy: {bwlimit: \"" + in + "\"}\n")); err == nil {
			t.Errorf("%q passed", in)
		}
	}
}

func TestSameScene(t *testing.T) {
	// Oshashes that YAML could take for numbers stay as written.
	c, err := Parse([]byte("same_scene:\n  keep_both: [1234567890123456, 12345678901234e5]\n  keep_destination: {0123456789012345: 00000000000000a1}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s := c.SameScene; s.Mode != "keep_best" || strings.Join(s.KeepBoth, " ") != "1234567890123456 12345678901234e5" || s.KeepDestination["0123456789012345"] != "00000000000000a1" {
		t.Fatalf("%+v", s)
	}
	for _, in := range []string{
		"{mode: best}", "{keep_both: [scene.mp4]}", "{keep_destination: {a1: b2}}",
		"{keep_destination: {0123456789abcdef: 0123456789abcdef}}",
		"{keep_both: [0123456789abcdef], keep_source: [0123456789abcdef]}",
		"{keep_both: [0123456789abcdef], keep_destination: {0123456789abcdef: 1123456789abcdef}}",
	} {
		if _, err := Parse([]byte("same_scene: " + in + "\n")); err == nil {
			t.Errorf("%s passed", in)
		}
	}
}

// undo must find the journal whatever folder it is run from.
func TestRelativePathsAreBesideTheConfig(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte("list: a.yaml\njournal: b\nreports: c/d\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.List != filepath.Join(dir, "a.yaml") || c.Journal != filepath.Join(dir, "b") || c.Reports != filepath.Join(dir, "c", "d") {
		t.Fatalf("%q %q %q", c.List, c.Journal, c.Reports)
	}
}

func TestVerifyChecksum(t *testing.T) {
	c, err := Parse(nil)
	if err != nil || !c.Verify.ChecksumPresent() || !c.Verify.ChecksumCopied() {
		t.Fatalf("default: %+v %v", c.Verify, err)
	}
	if c, err := Parse([]byte("verify: {checksum: copied}\n")); err != nil || c.Verify.ChecksumPresent() || !c.Verify.ChecksumCopied() {
		t.Fatalf("copied: %+v %v", c.Verify, err)
	}
	if c, err := Parse([]byte("verify: {checksum: none}\n")); err != nil || c.Verify.ChecksumPresent() || c.Verify.ChecksumCopied() {
		t.Fatalf("none: %+v %v", c.Verify, err)
	}
	if _, err := Parse([]byte("verify: {checksum: some}\n")); err == nil {
		t.Error("checksum: some passed")
	}
}
