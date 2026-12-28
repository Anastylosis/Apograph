package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/update"
)

func TestVersion(t *testing.T) {
	status, asked := 200, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"tag_name": "v1.2.0", "body": "> **Read this first**"}`))
	}))
	defer srv.Close()
	defer func(old string) { update.API = old }(update.API)
	update.API = srv.URL
	at := func(version string, args ...string) string {
		t.Helper()
		cmd := NewRootCmd(version, "abc1234", "2026-01-02")
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%s %v: %v", version, args, err)
		}
		return out.String()
	}
	for version, want := range map[string]string{
		"v1.1.0": "Update available: v1.1.0 -> v1.2.0\n\n  Read this first\n\n" + update.Page,
		"v1.2.0": "You are running the latest version.",
		"v1.3.0": "newer than the latest release (v1.2.0)",
		"dev":    "Latest release: v1.2.0 (this is no release build)",
	} {
		if out := at(version, "version"); !strings.HasPrefix(out, "apograph "+version+" (abc1234, 2026-01-02)\n") || !strings.Contains(out, want) {
			t.Errorf("%s:\n%s", version, out)
		}
	}
	var rep versionReport
	if err := json.Unmarshal([]byte(at("v1.1.0", "version", "--json")), &rep); err != nil || !rep.UpdateAvailable || rep.Latest == nil || *rep.Latest != "v1.2.0" {
		t.Errorf("%+v %v", rep, err)
	}
	status = 404
	if out := at("v1.1.0", "version"); !strings.Contains(out, "Could not check for updates: ") {
		t.Error(out)
	}
	if out := at("v1.1.0", "--json", "version"); !strings.Contains(out, `"latest": null`) {
		t.Error(out)
	}
	asked = 0
	at("v1.1.0", "--version")
	if asked != 0 {
		t.Error("--version went online")
	}
}
