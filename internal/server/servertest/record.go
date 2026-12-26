//go:build integration

package servertest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// Recorder passes requests on to a server of the rig and keeps the answers.
type Recorder struct {
	// Base is the server's URL, which the recording leaves out.
	Base string

	mu  sync.Mutex
	all []exchange
}

var (
	token  = regexp.MustCompile(`eyJ[\w-]+\.[\w-]+\.[\w-]+`)
	secret = regexp.MustCompile(`(?i)("(?:[a-z_]*password|api_?key|jwt[a-z_]*|session[a-z_]*key|refreshToken|token)"\s*:\s*)"[^"]*"`)
)

func (c *Recorder) RoundTrip(r *http.Request) (*http.Response, error) {
	key, err := describe(r)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	x := exchange{Request: key, Status: resp.StatusCode, Type: resp.Header.Get("Content-Type")}
	if utf8.Valid(body) {
		text := strings.ReplaceAll(string(body), c.Base, "http://server.test")
		x.Body = secret.ReplaceAllString(token.ReplaceAllString(text, "token"), `$1"scrubbed"`)
	} else {
		x.Data = body
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.all = append(c.all, x)
	return resp, nil
}

func (c *Recorder) Save(file string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(c.all); err != nil {
		return err
	}
	return os.WriteFile(file, out.Bytes(), 0o644)
}

// Record runs the scenario against a rig destination and writes what it
// answered to file. It does so only for dev/record.sh, which puts the
// scenario's files in place.
func Record(t *testing.T, file, base string, open Open) {
	t.Helper()
	library := os.Getenv("APOGRAPH_RECORD")
	if library == "" {
		t.Skip("run dev/record.sh")
	}
	rec := &Recorder{Base: base}
	s, err := open(context.Background(), base, &http.Client{Transport: rec})
	if err != nil {
		t.Fatal(err)
	}
	err = Scenario(context.Background(), s, func(p string) error {
		return os.Remove(path.Join(library, strings.TrimPrefix(p, "/media/")))
	})
	if err != nil {
		// What led to it, for whoever records.
		n := len(rec.all)
		for _, x := range rec.all[max(0, n-6):] {
			t.Logf("%s\n  %d %.1500s", x.Request, x.Status, x.Body)
		}
		t.Fatal(err)
	}
	if err := rec.Save(file); err != nil {
		t.Fatal(err)
	}
}
