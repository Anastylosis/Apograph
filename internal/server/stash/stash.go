// Package stash is the Stash backend of server.Server, over stash-go.
package stash

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	stashgo "github.com/Anastylosis/stash-go"

	"github.com/Anastylosis/Apograph/internal/server"
)

// Tested is the Stash release stash-go is tested against.
const Tested = "v0.32.1"

type Server struct {
	c *stashgo.Client

	namingOnce sync.Once
	naming     string
	namingErr  error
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

const fileSelection = `id files { id path size duration height video_codec fingerprints { type value } }`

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
		ID: f.ID, Path: f.Path, Size: f.Size, Duration: f.Duration, Height: f.Height, Codec: f.VideoCodec,
		Oshash: os, Phash: ph,
	}
}

// SceneFrom maps a stash-go scene to Apograph's model.
func SceneFrom(sc stashgo.Scene) server.Scene {
	out := server.Scene{
		ID: sc.ID, Title: sc.Title, Date: sc.Date, Code: sc.Code, Details: sc.Details, Director: sc.Director,
		URLs: sc.URLs, Studio: studioFrom(sc.Studio), StashIDs: stashIDs(sc.StashIDs),
	}
	for _, p := range sc.Performers {
		out.Performers = append(out.Performers, server.Performer{
			ID: p.ID, Name: p.Name, Gender: server.NormalizeGender(p.Gender), StashIDs: stashIDs(p.StashIDs),
		})
	}
	for _, t := range sc.Tags {
		out.Tags = append(out.Tags, t.Name)
	}
	for _, f := range sc.Files {
		out.Files = append(out.Files, fileFrom(f))
	}
	return out
}

func studioFrom(st *stashgo.Studio) *server.Studio {
	if st == nil {
		return nil
	}
	return &server.Studio{ID: st.ID, Name: st.Name, StashIDs: stashIDs(st.StashIDs), Parent: studioFrom(st.ParentStudio)}
}

func stashIDs(ids []stashgo.StashID) []server.StashID {
	var out []server.StashID
	for _, s := range ids {
		out = append(out, server.StashID{Endpoint: s.Endpoint, ID: s.ID})
	}
	return out
}

const studioSelection = `id name parent_studio { id name parent_studio { id name parent_studio { id name parent_studio { id name parent_studio { id name } } } } }`

const sceneSelection = `id title date code details director urls stash_ids { endpoint stash_id }
  tags { name }
  studio { stash_ids { endpoint stash_id } ` + studioSelection + ` }
  performers { id name gender stash_ids { endpoint stash_id } }
  files { id path size duration height video_codec fingerprints { type value } }`

const scenePage = 250

func (s *Server) scenes(ctx context.Context, criteria map[string]any) ([]server.Scene, error) {
	var out []server.Scene
	for page := 1; ; page++ {
		scenes, total, err := s.c.FindScenesSelecting(ctx, stashgo.SceneFilter{Criteria: criteria}, sceneSelection, page, scenePage)
		if err != nil {
			return nil, err
		}
		for _, sc := range scenes {
			out = append(out, SceneFrom(sc))
		}
		server.Step(ctx, len(out), total)
		if len(scenes) == 0 || len(out) >= total {
			return out, nil
		}
	}
}

func (s *Server) ScenesByPerformer(ctx context.Context, name string) ([]server.Scene, error) {
	id, found, err := s.c.FindPerformerIDByName(ctx, name)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("performer %q: %w", name, server.ErrNotFound)
	}
	return s.scenes(ctx, map[string]any{"performers": map[string]any{"value": []string{id}, "modifier": "INCLUDES"}})
}

func (s *Server) ScenesByStudio(ctx context.Context, name string) ([]server.Scene, error) {
	id, found, err := s.c.FindStudioIDByName(ctx, name)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("studio %q: %w", name, server.ErrNotFound)
	}
	return s.scenes(ctx, map[string]any{"studios": map[string]any{"value": []string{id}, "modifier": "INCLUDES", "depth": -1}})
}

const hashBatch = 100

func (s *Server) OshashPaths(ctx context.Context, hashes []string) (map[string][]string, error) {
	have := map[string][]string{}
	for start := 0; start < len(hashes); start += hashBatch {
		chunk := hashes[start:min(start+hashBatch, len(hashes))]
		var q strings.Builder
		vars := map[string]any{}
		q.WriteString("query(")
		for i, h := range chunk {
			if i > 0 {
				q.WriteString(", ")
			}
			fmt.Fprintf(&q, "$h%d: String!", i)
			vars[fmt.Sprintf("h%d", i)] = h
		}
		q.WriteString(") {")
		for i := range chunk {
			fmt.Fprintf(&q, " s%d: findSceneByHash(input: {oshash: $h%d}) { files { path fingerprints { type value } } }", i, i)
		}
		q.WriteString(" }")
		raw, err := s.c.Execute(ctx, q.String(), vars)
		if err != nil {
			return nil, err
		}
		var found map[string]*struct {
			Files []struct {
				Path         string
				Fingerprints []struct{ Type, Value string }
			}
		}
		if err := json.Unmarshal(raw, &found); err != nil {
			return nil, err
		}
		for i, h := range chunk {
			sc := found[fmt.Sprintf("s%d", i)]
			if sc == nil {
				continue
			}
			paths := []string{}
			for _, f := range sc.Files {
				for _, fp := range f.Fingerprints {
					if fp.Type == "oshash" && fp.Value == h {
						paths = append(paths, f.Path)
					}
				}
			}
			have[h] = paths
		}
	}
	return have, nil
}

func (s *Server) Scan(ctx context.Context, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	id, err := s.c.MetadataScan(ctx, stashgo.ScanOptions{Paths: paths})
	if err != nil {
		return err
	}
	return s.wait(ctx, id)
}

// ScanVideos scans the folders: Stash then also sees what left them.
func (s *Server) ScanVideos(ctx context.Context, _, folders []string) error {
	return s.Scan(ctx, folders)
}

// AttachSubtitles scans the videos' folders once more: Stash can read a
// subtitle before it knows its video's path, and then leaves it off.
func (s *Server) AttachSubtitles(ctx context.Context, files []string) error {
	return s.Scan(ctx, server.Folders(files))
}

func (s *Server) wait(ctx context.Context, id string) error {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		job, found, err := s.c.FindJob(ctx, id)
		if err != nil {
			if ctx.Err() != nil {
				return s.stop(id, ctx.Err())
			}
			return err
		}
		if !found {
			// Stash keeps the last finished jobs; one gone without a
			// result was lost, as when Stash restarts mid-job.
			return fmt.Errorf("stash: job %s left the queue without a result (was Stash restarted?)", id)
		}
		switch job.Status {
		case stashgo.JobFinished:
			return nil
		case stashgo.JobFailed, stashgo.JobCancelled:
			msg := ""
			if job.Error != nil {
				msg = ": " + *job.Error
			}
			return fmt.Errorf("stash: job %s (%s) %s%s", id, job.Description, job.Status, msg)
		}
		select {
		case <-ctx.Done():
			return s.stop(id, ctx.Err())
		case <-t.C:
		}
	}
}

// stop asks Stash to stop a job Apograph no longer waits for, so a cut
// run leaves nothing working on the server.
func (s *Server) stop(id string, cause error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.c.StopJob(ctx, id); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}
