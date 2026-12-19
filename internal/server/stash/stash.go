// Package stash is the Stash backend of server.Server, over stash-go.
package stash

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	stashgo "github.com/Anastylosis/stash-go"

	"github.com/Anastylosis/Apograph/internal/server"
)

// Tested is the Stash release stash-go is tested against.
const Tested = "v0.32.1"

type Server struct {
	c *stashgo.Client
}

var _ server.Server = (*Server)(nil)

// Options are how to reach and authenticate to Stash. A username and
// password log in for a session cookie; an API key wins over both.
type Options struct {
	URL      string
	APIKey   string
	Username string
	Password string
	HTTP     *http.Client
}

// ErrUnauthorized means Stash refused the request for want of credentials.
var ErrUnauthorized = errors.New("stash: unauthorized")

// Open connects and checks the credentials with one cheap request.
func Open(ctx context.Context, o Options) (*Server, error) {
	hc := o.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	opts := []stashgo.Option{stashgo.WithHTTPClient(hc)}
	switch {
	case o.APIKey != "":
		opts = append(opts, stashgo.WithAPIKey(o.APIKey))
	case o.Username != "":
		ck, err := login(ctx, hc, o.URL, o.Username, o.Password)
		if err != nil {
			return nil, err
		}
		opts = append(opts, stashgo.WithCookie(ck))
	}
	s := &Server{c: stashgo.NewClient(o.URL, opts...)}
	if _, err := s.c.SystemStatus(ctx); err != nil {
		return nil, mapErr(err)
	}
	// systemStatus answers without auth; a scene query does not.
	if _, _, err := s.c.FindScenesSelecting(ctx, stashgo.SceneFilter{}, "id", 1, 1); err != nil {
		return nil, mapErr(err)
	}
	return s, nil
}

func mapErr(err error) error {
	var he *stashgo.HTTPError
	if errors.As(err, &he) && (he.StatusCode == http.StatusUnauthorized || he.StatusCode == http.StatusForbidden) {
		return fmt.Errorf("%w: %w", ErrUnauthorized, err)
	}
	var ae *stashgo.APIError
	if errors.As(err, &ae) {
		for _, e := range ae.Errors {
			if strings.Contains(strings.ToLower(e.Message), "unauthori") {
				return fmt.Errorf("%w: %w", ErrUnauthorized, err)
			}
		}
	}
	return err
}

// login posts Stash's login form and returns its session cookie.
func login(ctx context.Context, hc *http.Client, base, user, pass string) (*http.Cookie, error) {
	root := strings.TrimSuffix(strings.TrimSuffix(base, "/"), "/graphql")
	form := url.Values{"username": {user}, "password": {pass}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, root+"/login", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	noRedirect := *hc
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Do(req)
	if err != nil {
		return nil, fmt.Errorf("stash: login: %w", err)
	}
	_ = resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Name == "session" && c.Value != "" {
			return c, nil
		}
	}
	return nil, fmt.Errorf("%w: login refused (HTTP %d)", ErrUnauthorized, resp.StatusCode)
}

func (s *Server) Kind() string { return "stash" }

func (s *Server) Info(ctx context.Context) (server.Info, error) {
	info := server.Info{Tested: Tested}
	v, err := s.c.ServerVersion(ctx)
	if err != nil {
		return info, err
	}
	info.Version = v.Version
	if info.Version == "" {
		info.Version = "build " + v.Hash
	}
	st, err := s.c.SystemStatus(ctx)
	if err != nil {
		return info, err
	}
	if st.Status != stashgo.SystemOK {
		info.Problem = "status " + string(st.Status)
		return info, nil
	}
	stats, err := s.c.LibraryStats(ctx)
	if err != nil {
		return info, err
	}
	info.Scenes = stats.SceneCount
	return info, nil
}

func (s *Server) Lacks() map[server.Capability]string { return nil }

const fileSelection = `id files { id path size duration height fingerprints { type value } }`

func (s *Server) AnyFile(ctx context.Context) (server.File, bool, error) {
	scenes, _, err := s.c.FindScenesSelecting(ctx, stashgo.SceneFilter{}, fileSelection, 1, 1)
	if err != nil || len(scenes) == 0 || len(scenes[0].Files) == 0 {
		return server.File{}, false, err
	}
	return fileFrom(scenes[0].Files[0]), true, nil
}

func fileFrom(f stashgo.File) server.File {
	os, _ := f.Fingerprint("oshash")
	ph, _ := f.Fingerprint("phash")
	return server.File{
		ID: f.ID, Path: f.Path, Size: f.Size, Duration: f.Duration, Height: f.Height,
		Oshash: os, Phash: ph,
	}
}
