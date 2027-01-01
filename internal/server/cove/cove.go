// Package cove is the Cove backend of server.Server, over cove-go.
package cove

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	covego "github.com/Anastylosis/cove-go"

	"github.com/Anastylosis/Apograph/internal/server"
)

type Server struct {
	c *covego.Client
}

var _ server.Server = (*Server)(nil)

// Options are how to reach and authenticate to Cove. A login wins over a
// token: Cove's token auth is slow.
type Options struct {
	URL      string
	APIToken string
	Username string
	Password string
	HTTP     *http.Client
}

// ErrUnauthorized means Cove wants credentials, or refused those given.
var ErrUnauthorized = errors.New("cove: unauthorized")

// errUntrusted is no ErrUnauthorized: a login does not help.
var errUntrusted = errors.New("cove: sign-in is off, but Cove does not trust the address in server.url and refused the request; it may have turned sign-in on because of it. Add the address to security.trustedHosts in Cove's config")

// Open connects and checks the credentials with one cheap request.
func Open(ctx context.Context, o Options) (*Server, error) {
	hc := o.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	opts := []covego.Option{covego.WithHTTPClient(hc)}
	if o.Username != "" {
		opts = append(opts, covego.WithLogin(o.Username, o.Password))
	} else if o.APIToken != "" {
		opts = append(opts, covego.WithAPIToken(o.APIToken))
	}
	s := &Server{c: covego.NewClient(o.URL, opts...)}
	if err := s.c.Health(ctx); err != nil {
		return nil, err
	}
	open := o.Username == "" && o.APIToken == ""
	if open {
		// Ask before trying: a Cove with sign-in off turns it on when a
		// request comes from an address it does not trust.
		st, err := s.c.Status(ctx)
		if err != nil {
			return nil, err
		}
		if st.AuthEnabled {
			return nil, fmt.Errorf("%w: sign-in is on", ErrUnauthorized)
		}
	}
	if _, err := s.c.Stats(ctx); err != nil {
		var he *covego.HTTPError
		if open && errors.As(err, &he) && he.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("%w: %w", errUntrusted, err)
		}
		if errors.As(err, &he) && (he.StatusCode == http.StatusUnauthorized || he.StatusCode == http.StatusForbidden) {
			return nil, fmt.Errorf("%w: %w", ErrUnauthorized, err)
		}
		return nil, err
	}
	return s, nil
}

func (s *Server) Kind() string { return "cove" }

func (s *Server) Info(ctx context.Context) (server.Info, error) {
	info := server.Info{Tested: covego.TestedCoveVersion}
	st, err := s.c.Status(ctx)
	if err != nil {
		return info, err
	}
	info.Version = st.Version
	if st.MigrationRequired {
		info.Problem = "needs a migration"
		return info, nil
	}
	stats, err := s.c.Stats(ctx)
	if err != nil {
		return info, err
	}
	info.Scenes = stats.VideoCount
	return info, nil
}

const unsupported = "not supported on Cove yet"

// Lacks lists what PLAN.md leaves open for Cove until each is tried on the
// rig.
func (s *Server) Lacks() map[server.Capability]string {
	return map[server.Capability]string{
		server.CapGalleries:      unsupported,
		server.CapPerformerImage: unsupported,
		server.CapPreviews:       unsupported,
	}
}

func (s *Server) AnyFile(ctx context.Context) (server.File, bool, error) {
	vs, _, err := s.c.FindVideos(ctx, covego.VideoFilter{}, covego.ListOptions{PerPage: 1})
	if err != nil || len(vs) == 0 {
		return server.File{}, false, err
	}
	// A listed video carries no fingerprints; the video itself does.
	v, err := s.c.GetVideo(ctx, vs[0].ID)
	if err != nil {
		return server.File{}, false, err
	}
	f := v.PrimaryFile()
	if f == nil {
		return server.File{}, false, nil
	}
	return fileFrom(*f), true, nil
}

func fileFrom(f covego.VideoFile) server.File {
	return server.File{
		ID: strconv.Itoa(f.ID), Path: f.Path, Size: f.Size, Duration: f.Duration, Height: f.Height, Codec: f.VideoCodec,
		Oshash: f.Fingerprint("oshash"), Phash: f.Fingerprint("phash"),
	}
}

// detailWorkers bounds the per-video requests: a listing carries no
// fingerprints, so each video is fetched on its own.
const detailWorkers = 8

func deref[T ~string](s *T) T {
	if s == nil {
		return ""
	}
	return *s
}

type catalog struct {
	studios    map[int]covego.Studio
	genders    map[int]string
	performers map[int]covego.Performer
}

func (s *Server) catalog(ctx context.Context) (*catalog, error) {
	studios, err := s.c.FindAllStudios(ctx, covego.StudioFilter{})
	if err != nil {
		return nil, err
	}
	performers, err := s.c.FindAllPerformers(ctx, covego.PerformerFilter{})
	if err != nil {
		return nil, err
	}
	c := &catalog{studios: map[int]covego.Studio{}, genders: map[int]string{}, performers: map[int]covego.Performer{}}
	for _, st := range studios {
		c.studios[st.ID] = st
	}
	for _, p := range performers {
		c.genders[p.ID] = server.NormalizeGender(string(deref(p.Gender)))
		c.performers[p.ID] = p
	}
	return c, nil
}

func remoteIDs(rs []covego.RemoteID) []server.StashID {
	var out []server.StashID
	for _, r := range rs {
		out = append(out, server.StashID{Endpoint: r.Endpoint, ID: r.RemoteID})
	}
	return out
}

func (c *catalog) studio(id *int) *server.Studio {
	if id == nil {
		return nil
	}
	var head, tail *server.Studio
	seen := map[int]bool{}
	for cur := id; cur != nil && !seen[*cur]; {
		seen[*cur] = true
		st, ok := c.studios[*cur]
		if !ok {
			break
		}
		node := &server.Studio{ID: strconv.Itoa(st.ID), Name: st.Name, StashIDs: remoteIDs(st.RemoteIDs)}
		if head == nil {
			head = node
		} else {
			tail.Parent = node
		}
		tail = node
		cur = st.ParentID
	}
	return head
}

func (c *catalog) scene(v *covego.Video) server.Scene {
	sc := server.Scene{
		ID: strconv.Itoa(v.ID), Title: deref(v.Title), Date: deref(v.Date), Code: deref(v.Code),
		Details: deref(v.Details), Director: deref(v.Director), URLs: v.URLs,
		Studio: c.studio(v.StudioID), StashIDs: remoteIDs(v.RemoteIDs),
	}
	for _, p := range v.Performers {
		sc.Performers = append(sc.Performers, server.Performer{
			ID: strconv.Itoa(p.ID), Name: p.Name, Gender: c.genders[p.ID], StashIDs: remoteIDs(c.performers[p.ID].RemoteIDs),
		})
	}
	for _, t := range v.Tags {
		sc.Tags = append(sc.Tags, t.Name)
	}
	// The played file first, as Stash lists a scene's primary file.
	if pf := v.PrimaryFile(); pf != nil {
		sc.Files = append(sc.Files, fileFrom(*pf))
	}
	for _, f := range v.Files {
		if pf := v.PrimaryFile(); pf == nil || f.ID != pf.ID {
			sc.Files = append(sc.Files, fileFrom(f))
		}
	}
	return sc
}

func (s *Server) scenes(ctx context.Context, f covego.VideoFilter) ([]server.Scene, error) {
	listed, err := s.c.FindAllVideos(ctx, f, nil)
	if err != nil {
		return nil, err
	}
	ids := make([]int, len(listed))
	for i, v := range listed {
		ids[i] = v.ID
	}
	return s.details(ctx, ids)
}

// details fetches each video in full: a listing has no fingerprints.
func (s *Server) details(ctx context.Context, ids []int) ([]server.Scene, error) {
	cat, err := s.catalog(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]server.Scene, len(ids))
	err = parallel(ctx, len(ids), func(ctx context.Context, i int) error {
		v, err := s.c.GetVideo(ctx, ids[i])
		if err != nil {
			return err
		}
		out[i] = cat.scene(v)
		return nil
	})
	return out, err
}

// safely makes a panic an error: on another goroutine no caller could
// recover it.
func safely(do func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("cove: panic: %v", p)
		}
	}()
	return do()
}

// parallel runs do for 0..n-1 on detailWorkers goroutines. The first error
// ends it: a server gone silent would let every item wait for its timeout.
func parallel(ctx context.Context, n int, do func(ctx context.Context, i int) error) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	jobs := make(chan int)
	var done atomic.Int64
	var wg sync.WaitGroup
	for range detailWorkers {
		wg.Go(func() {
			for i := range jobs {
				if ctx.Err() != nil {
					continue
				}
				if err := safely(func() error { return do(ctx, i) }); err != nil {
					stop(err)
					continue
				}
				server.Step(ctx, int(done.Add(1)), n)
			}
		})
	}
	for i := range n {
		if ctx.Err() != nil {
			break
		}
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return context.Cause(ctx)
}

func (s *Server) ScenesByPerformer(ctx context.Context, name string) ([]server.Scene, error) {
	p, err := s.c.FindPerformerByName(ctx, name)
	if errors.Is(err, covego.ErrNotFound) {
		return nil, fmt.Errorf("performer %q: %w", name, server.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return s.scenes(ctx, covego.VideoFilter{PerformerIDs: []int{p.ID}})
}

func (s *Server) ScenesByStudio(ctx context.Context, name string) ([]server.Scene, error) {
	st, err := s.c.FindStudioByName(ctx, name)
	if errors.Is(err, covego.ErrNotFound) {
		return nil, fmt.Errorf("studio %q: %w", name, server.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	all, err := s.c.FindAllStudios(ctx, covego.StudioFilter{})
	if err != nil {
		return nil, err
	}
	children := map[int][]int{}
	for _, c := range all {
		if c.ParentID != nil {
			children[*c.ParentID] = append(children[*c.ParentID], c.ID)
		}
	}
	ids := []int{st.ID}
	for i := 0; i < len(ids); i++ {
		for _, c := range children[ids[i]] {
			if !slices.Contains(ids, c) {
				ids = append(ids, c)
			}
		}
	}
	return s.scenes(ctx, covego.VideoFilter{StudioIDs: ids})
}

// OshashPaths gives every file of a video holding the oshash: a listing
// carries no fingerprints.
func (s *Server) OshashPaths(ctx context.Context, hashes []string) (map[string][]string, error) {
	found := make([][]string, len(hashes))
	err := parallel(ctx, len(hashes), func(ctx context.Context, i int) error {
		vs, err := s.c.FindVideosByFingerprint(ctx, "oshash", hashes[i])
		if len(vs) > 0 {
			found[i] = []string{}
		}
		for _, v := range vs {
			for _, f := range v.Files {
				found[i] = append(found[i], f.Path)
			}
		}
		return err
	})
	out := map[string][]string{}
	for i, h := range hashes {
		if found[i] != nil {
			out[h] = found[i]
		}
	}
	return out, err
}

func (s *Server) Scan(ctx context.Context, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	id, err := s.c.StartScan(ctx, covego.ScanOptions{Paths: paths})
	if err != nil {
		return err
	}
	_, err = s.wait(ctx, id, time.Second)
	return err
}

// ScanVideos scans the files alone: a folder's scan also makes a text of
// every subtitle in it.
func (s *Server) ScanVideos(ctx context.Context, files, _ []string) error {
	return s.Scan(ctx, files)
}

// AttachSubtitles rescans each video: a scan passes over a file it knows, and
// keeps a renamed subtitle under its old name too.
func (s *Server) AttachSubtitles(ctx context.Context, files []string) error {
	var errs []error
	for _, f := range files {
		v, err := s.c.FindVideoByPath(ctx, f)
		var id string
		if err == nil {
			id, err = s.c.RescanVideo(ctx, v.ID)
		}
		if err == nil {
			_, err = s.wait(ctx, id, 200*time.Millisecond)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", f, err))
		}
		if ctx.Err() != nil {
			break
		}
	}
	return errors.Join(errs...)
}

// wait waits for a job; a cut wait cancels the job, so a cut run leaves
// nothing working on the server.
func (s *Server) wait(ctx context.Context, id string, poll time.Duration) (*covego.Job, error) {
	j, err := s.c.WaitJob(ctx, id, poll)
	if err != nil && ctx.Err() != nil && id != "" {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if cerr := s.c.CancelJob(stopCtx, id); cerr != nil {
			err = errors.Join(err, cerr)
		}
	}
	return j, err
}
