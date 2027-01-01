package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/config"
)

type answers struct {
	key   string
	asked int
}

func (a *answers) Prompt(string, bool) (string, error) {
	a.asked++
	if a.key == "" {
		return "", errors.New("nobody there")
	}
	return a.key, nil
}

func TestOpenStashAsksForTheKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("ApiKey") != "right" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "systemStatus") {
			_, _ = io.WriteString(w, `{"data":{"systemStatus":{"status":"OK"}}}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":{"findScenes":{"count":0,"scenes":[]}}}`)
	}))
	defer srv.Close()
	ctx := context.Background()
	stash := config.Server{Kind: config.KindStash, URL: srv.URL}

	a := &answers{key: "right"}
	if s, err := openServer(ctx, "source", stash, a); err != nil || s.Kind() != "stash" || a.asked != 1 {
		t.Errorf("%v, asked %d times", err, a.asked)
	}
	if _, err := openServer(ctx, "source", stash, &answers{key: "wrong"}); err == nil {
		t.Error("a wrong key was taken")
	}
	if _, err := openServer(ctx, "source", stash, &answers{}); err == nil {
		t.Error("no answer was taken for a key")
	}
	if _, err := openServer(ctx, "source", config.Server{Kind: config.KindStash}, nil); err == nil || !strings.Contains(err.Error(), "source.server.url") {
		t.Errorf("no url: %v", err)
	}
	if _, err := openServer(ctx, "source", config.Server{Kind: "plex", URL: srv.URL}, a); err == nil || !strings.Contains(err.Error(), "plex") {
		t.Errorf("unknown kind: %v", err)
	}
	if _, err := openServer(ctx, "source", config.Server{Kind: config.KindCove, URL: srv.URL, APIKey: "x"}, a); err == nil {
		t.Error("a server that is not Cove was taken for one")
	}
	if _, err := openFS(ctx, config.SSH{}); err == nil {
		t.Error("no host was dialled")
	}
}

// Without a server there is nil, which callers go by, and not a nil *Server.
func TestAServerThatIsDownIsNil(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer down.Close()
	for _, kind := range []string{config.KindStash, config.KindCove} {
		s, err := openServer(context.Background(), "source", config.Server{Kind: kind, URL: down.URL, APIKey: "key", Username: "me", Password: "pw"}, nil)
		if err == nil || s != nil {
			t.Errorf("%s: %T, %v", kind, s, err)
		}
	}
}

// A Cove is asked for a login only when its sign-in is on.
func TestACoveWithoutCredentials(t *testing.T) {
	for _, signIn := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api/system/status" {
				_, _ = fmt.Fprintf(w, `{"authEnabled":%t}`, signIn)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		}))
		s, err := openServer(t.Context(), "source", config.Server{Kind: config.KindCove, URL: srv.URL}, nil)
		if signIn != errors.Is(err, config.ErrNoCredentials) || signIn != (s == nil) {
			t.Errorf("sign-in %t: %v, %v", signIn, s, err)
		}
		srv.Close()
	}
}
