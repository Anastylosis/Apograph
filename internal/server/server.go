// Package server is what Apograph asks of a media server, in its own model,
// so a step works the same against Stash and Cove. The interface grows with
// the steps that need it.
package server

import (
	"context"
	"errors"
	"sort"
	"strings"
	"unicode"
)

// Server is one library's media server.
type Server interface {
	// Kind is config.KindStash or config.KindCove.
	Kind() string
	Info(ctx context.Context) (Info, error)
	// Lacks names what this backend cannot do, each with the reason, so a
	// step skips with a message instead of failing.
	Lacks() map[Capability]string
	// AnyFile is some file the server knows, for checking the path mapping.
	AnyFile(ctx context.Context) (File, bool, error)
	// ScenesByPerformer is every scene crediting the performer with this
	// name; ErrNotFound when there is no such performer.
	ScenesByPerformer(ctx context.Context, name string) ([]Scene, error)
	// ScenesByStudio is every scene of this studio and its sub-studios, at
	// any depth.
	ScenesByStudio(ctx context.Context, name string) ([]Scene, error)
	// HaveOshashes reports which of these oshashes a file on the server has.
	HaveOshashes(ctx context.Context, hashes []string) (map[string]bool, error)
	// Scan has the server scan these server paths, files or folders, and
	// waits until it has.
	Scan(ctx context.Context, paths []string) error
}

// ErrNotFound means a performer or studio named in a selection does not
// exist on the server.
var ErrNotFound = errors.New("not found")

// Info is a server's version and readiness.
type Info struct {
	Version string
	// Tested is the release this backend is tested against.
	Tested string
	// Problem is non-empty when the server is up but not usable as it is
	// (needs setup or a migration).
	Problem string
	Scenes  int
}

// Scene is a scene (Stash) or video (Cove) with what naming and moving use.
type Scene struct {
	ID         string
	Title      string
	Date       string
	Code       string
	Studio     *Studio
	Performers []Performer
	StashIDs   []StashID
	Files      []File
}

// Studio carries its parent chain.
type Studio struct {
	ID     string
	Name   string
	Parent *Studio
}

type Performer struct {
	ID     string
	Name   string
	Gender string // Stash's vocabulary: FEMALE, MALE, TRANSGENDER_FEMALE, ...
}

// StashID links a scene to a stash-box; Cove calls it a remote id.
type StashID struct {
	Endpoint string
	ID       string
}

// File is a video file as the server sees it: Path is a server path.
type File struct {
	ID       string
	Path     string
	Size     int64
	Duration float64
	Height   int
	Oshash   string
	Phash    string
}

// Capability is something a step needs that a backend may lack.
type Capability string

const (
	CapSetPhash       Capability = "set-phash"
	CapCaptions       Capability = "captions"
	CapGalleries      Capability = "galleries"
	CapPerformerImage Capability = "performer-image"
	CapStudioParents  Capability = "studio-parents"
	CapPreviews       Capability = "copy-previews"
)

// LacksList is Lacks grouped by reason: "reason: cap, cap".
func LacksList(s Server) []string {
	by := map[string][]string{}
	for c, why := range s.Lacks() {
		by[why] = append(by[why], string(c))
	}
	var out []string
	for why, caps := range by {
		sort.Strings(caps)
		out = append(out, why+": "+strings.Join(caps, ", "))
	}
	sort.Strings(out)
	return out
}

// NormalizeGender maps a gender to Stash's vocabulary (TRANSGENDER_FEMALE),
// which the naming rules are written in. Cove spells it TransgenderFemale.
func NormalizeGender(g string) string {
	var b strings.Builder
	prevLower := false
	for _, r := range strings.TrimSpace(g) {
		switch {
		case r == '-' || r == ' ' || r == '_':
			b.WriteByte('_')
			prevLower = false
			continue
		case unicode.IsUpper(r) && prevLower:
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToUpper(r))
		prevLower = unicode.IsLower(r)
	}
	return b.String()
}
