package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompare(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
		ok   bool
	}{
		{"v1.2.3", "1.2.3", 0, true},
		{"v1.10.0", "v1.9.9", 1, true},
		{"v1.0.0-rc.1", "v1.0.0", -1, true},
		{"v1.0.0-rc.2", "v1.0.0-rc.10", -1, true},
		// Built after the tag, not before it.
		{"v1.0.0-3-gabc1234", "v1.0.0", 1, true},
		{"v1.0.0-dirty", "v1.0.0", 1, true},
		{"v1.0.0+meta", "v1.0.0", 0, true},
		{"dev", "v1.0.0", 0, false},
		{"v1.0", "v1.0.0", 0, false},
	} {
		if got, ok := Compare(tc.a, tc.b); got != tc.want || ok != tc.ok {
			t.Errorf("%s, %s: %d %v", tc.a, tc.b, got, ok)
		}
	}
}

func TestLatest(t *testing.T) {
	var status int
	var body, agent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent = r.UserAgent()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	defer func(old string) { API = old }(API)
	API = srv.URL

	status, body = 200, `{"tag_name": "v1.2.0\u001b[31m", "body": "\r\n> **Faster runs**\r\n>\r\n> Read this.\u001b\r\n\r\n## Changes\r\n> not this"}`
	r, err := Latest(context.Background(), "v1.1.0")
	if err != nil || r.Tag != "v1.2.0[31m" || r.Note != "Faster runs\n\nRead this." {
		t.Errorf("%+v %v", r, err)
	}
	if agent != "apograph/v1.1.0" {
		t.Errorf("sent as %q", agent)
	}
	body = `{"tag_name": "v1.2.0", "body": "## Changes\n> quoted further down"}`
	if r, err := Latest(context.Background(), "dev"); err != nil || r.Note != "" {
		t.Errorf("%+v %v", r, err)
	}
	for _, tc := range []struct {
		status     int
		body, says string
	}{{404, "", "no release"}, {403, "", "403"}, {200, "<html>", "answer"}, {200, "{}", "named no release"}} {
		status, body = tc.status, tc.body
		if _, err := Latest(context.Background(), "dev"); err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%d %q: %v", tc.status, tc.body, err)
		}
	}
}
