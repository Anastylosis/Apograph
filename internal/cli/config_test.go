package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewRootCmd("test", "", "")
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestConfigInitAndCheck(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.yaml")
	if _, err := run(t, "config", "init", "-c", p); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(p); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("written: %v %v", fi, err)
	}
	if _, err := run(t, "config", "init", "-c", p); err == nil {
		t.Fatal("init replaced an existing file without --force")
	}
	if out, err := run(t, "config", "check", "-c", p); err != nil || !strings.Contains(out, ": ok") {
		t.Fatalf("%s %v", out, err)
	}
	if err := os.WriteFile(p, []byte("layout: {dated: \"{studio}/{nope}\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "config", "check", "-c", p); err == nil || !strings.Contains(out, "unknown token") {
		t.Fatalf("bad template passed: %s", out)
	}
	if err := os.WriteFile(p, []byte("mode: mirror\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "config", "check", "-c", p); err == nil {
		t.Fatal("invalid config passed")
	}
}

func TestConfigInitFromPromote(t *testing.T) {
	dir := t.TempDir()
	p, old := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "config.toml")
	if err := os.WriteFile(old, []byte("dest_root = \"/srv/videos\"\ncolour = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "config", "init", "-c", p, "--from-promote", old); err != nil || !strings.Contains(out, "- not carried over: colour") {
		t.Fatalf("%s %v", out, err)
	}
	if data, err := os.ReadFile(p); err != nil || !strings.Contains(string(data), "/srv/videos") {
		t.Fatalf("%s %v", data, err)
	}
	if _, err := run(t, "config", "check", "-c", p); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "config", "init", "-c", p, "--from-promote", old); err == nil {
		t.Fatal("replaced a config without --force")
	}
	// A bad file leaves the old config alone.
	if _, err := run(t, "config", "init", "--force", "-c", p, "--from-promote", p); err == nil {
		t.Fatal("YAML passed for promote.py's config")
	}
	if data, _ := os.ReadFile(p); !strings.Contains(string(data), "/srv/videos") {
		t.Fatal("the config was lost")
	}
}

func TestDoctorNeedsAServer(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	if _, err := run(t, "config", "init", "-c", p); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, "doctor", "--json", "-c", p)
	if err == nil || !strings.Contains(out, `"status": "fail"`) || !strings.Contains(out, "server.url is not set") {
		t.Fatalf("%s %v", out, err)
	}
}
