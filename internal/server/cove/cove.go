// Package cove is the Cove backend of server.Server, over cove-go.
package cove

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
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

var ErrUnauthorized = errors.New("cove: unauthorized")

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
	if _, err := s.c.Stats(ctx); err != nil {
		var he *covego.HTTPError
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

const unchecked = "not yet checked against Cove " + covego.TestedCoveVersion

// Lacks lists what PLAN.md leaves open for Cove until each is tried on the
// rig.
func (s *Server) Lacks() map[server.Capability]string {
	return map[server.Capability]string{
		server.CapSetPhash:       unchecked,
		server.CapCaptions:       unchecked,
		server.CapGalleries:      unchecked,
		server.CapPerformerImage: unchecked,
		server.CapStudioParents:  unchecked,
		server.CapPreviews:       unchecked,
	}
}

func (s *Server) AnyFile(ctx context.Context) (server.File, bool, error) {
	vs, _, err := s.c.FindVideos(ctx, covego.VideoFilter{}, 1, 1)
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
		ID: strconv.Itoa(f.ID), Path: f.Path, Size: f.Size, Duration: f.Duration, Height: f.Height,
		Oshash: f.Fingerprint("oshash"), Phash: f.Fingerprint("phash"),
	}
}
