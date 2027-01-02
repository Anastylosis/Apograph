// Package server is what Apograph asks of a media server, in its own model,
// so a step works the same against Stash and Cove. The interface grows with
// the steps that need it.
package server

import (
	"context"
	"errors"
	"path"
	"slices"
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
	// Libraries are the server folders the server scans for videos.
	Libraries(ctx context.Context) ([]string, error)
	// AnyFile is some file the server knows, for checking the path mapping.
	AnyFile(ctx context.Context) (File, bool, error)
	// ScenesByPerformer is every scene crediting the performer with this
	// name; ErrNotFound when there is no such performer.
	ScenesByPerformer(ctx context.Context, name string) ([]Scene, error)
	// ScenesByStudio is every scene of this studio and its sub-studios, at
	// any depth.
	ScenesByStudio(ctx context.Context, name string) ([]Scene, error)
	// OshashPaths has a key for each of these oshashes a file on the
	// server has, with the server paths of the files holding it. A backend
	// that cannot tell which file of a scene holds it gives all of them.
	OshashPaths(ctx context.Context, hashes []string) (map[string][]string, error)
	// Scan has the server scan these server paths, files or folders, and
	// waits until it has.
	Scan(ctx context.Context, paths []string) error
	// ScanVideos is Scan for videos that arrived or were renamed: files are
	// their paths, and folders the ones they left and went to. A backend
	// uses whichever suits it.
	ScanVideos(ctx context.Context, files, folders []string) error
	// AttachSubtitles has the server look again at the subtitles beside
	// these videos, which it knows by now, and waits until it has.
	AttachSubtitles(ctx context.Context, files []string) error

	// ScenesByOshash is the scene holding a file with each oshash.
	ScenesByOshash(ctx context.Context, hashes []string) (map[string]Scene, error)
	// ScenesByStashID is the scenes carrying each stash-box id, whatever
	// the endpoint: two servers may reach one box by different ones.
	ScenesByStashID(ctx context.Context, ids []string) (map[string][]Scene, error)
	// StashBoxes are the stash-boxes the server is set up with.
	StashBoxes(ctx context.Context) ([]Box, error)
	SetPhash(ctx context.Context, fileID, phash string) error
	// SetOshash gives the file at a server path the oshash its server did
	// not compute. One that has an oshash keeps it.
	SetOshash(ctx context.Context, path, oshash string) error
	// Identify matches the scenes on the stash-boxes, in order, and waits.
	Identify(ctx context.Context, sceneIDs []string, o IdentifyOptions) error
	UpdateScene(ctx context.Context, id string, u SceneUpdate) error
	// Ensure* find an entity by its stash-box id, then by name, and create
	// it (with that id) when neither finds it.
	EnsurePerformer(ctx context.Context, name, gender string, id *StashID) (string, error)
	// EnsureStudio also links the studio under parentID ("" for none) when
	// it creates it, or when the one it finds has no parent.
	EnsureStudio(ctx context.Context, name string, id *StashID, parentID string) (string, error)
	EnsureTag(ctx context.Context, name string) (string, error)
	// Picture is a performer's or studio's own picture, nil when it has none.
	Picture(ctx context.Context, k PictureOf, id string) ([]byte, error)
	SetPicture(ctx context.Context, k PictureOf, id string, picture []byte) error
	// FillPerformer has the server fetch what it lacks about the performer,
	// picture included, from their stash-box entry. One that cannot does
	// nothing.
	FillPerformer(ctx context.Context, id string, entry StashID) error
	// Cover is the scene's cover image, nil when it has none.
	Cover(ctx context.Context, sceneID string) ([]byte, error)
	// AbsorbScene merges the scene from into into, which keeps its own
	// metadata, and makes the file with fileID, one of from's, the one it
	// plays. When both are one scene only the last part is left to do.
	AbsorbScene(ctx context.Context, into, from, fileID string) error
	// ForgetFiles drops the records of files no longer on disk. Their
	// scenes have other files and stay.
	ForgetFiles(ctx context.Context, gone []File) error
	// SceneByID is the scene with this id; ErrNotFound when there is none.
	SceneByID(ctx context.Context, id string) (Scene, error)
	// Unmatch clears a scene's metadata and deletes the performers, studios
	// and tags left with no scene; it returns their names.
	Unmatch(ctx context.Context, sceneID string) ([]string, error)

	// AllScenes is every scene of the library, for the links view.
	AllScenes(ctx context.Context) ([]Scene, error)
	// ScenesLasting is every scene with a file whose duration is within
	// seconds of one of durations. A backend may give others too, when that
	// costs less than leaving them out.
	ScenesLasting(ctx context.Context, durations []float64, within float64) ([]Scene, error)
	// Generate makes the covers, previews, sprites and phashes the scenes
	// still lack, and waits for it.
	Generate(ctx context.Context, sceneIDs []string) error
	// PreviewFiles names the generated files of f, relative to the
	// generated folder; none when they are not named by oshash.
	PreviewFiles(ctx context.Context, f File) ([]string, error)
	Studios(ctx context.Context) ([]StudioNode, error)
	// SetStudioParent links a studio to a parent; "" unlinks it.
	SetStudioParent(ctx context.Context, id, parentID string) error
	DeleteStudio(ctx context.Context, id string) error
	// TagGalleries adds the performer and sets the studio (either may be
	// "") on the galleries and images under the server folder dir.
	TagGalleries(ctx context.Context, dir, performer, studio string) (galleries, images int, err error)
}

// StudioNode is a studio in the tree flatten works on.
type StudioNode struct {
	ID       string
	Name     string
	ParentID string
	// Used means something (a scene, an image, a gallery, a group) has the
	// studio itself.
	Used bool
}

// Box is a stash-box as a server knows it. Two servers may reach one box
// by different endpoints; the name tells them apart.
type Box struct {
	Name     string
	Endpoint string
}

// IdentifyOptions are how Identify writes what it finds: performers,
// studio and tags are merged and created when missing.
type IdentifyOptions struct {
	// Sources are stash-box endpoints, tried in order.
	Sources []string
	// ExcludeGenders are never added (Stash's vocabulary).
	ExcludeGenders []string
	// SkipMultipleTag tags a scene with several matches, where the server
	// can.
	SkipMultipleTag string
}

// SceneUpdate changes a scene: nil fields are left alone, and a non-nil
// empty list empties that list.
type SceneUpdate struct {
	Title, Code, Details, Director, Date *string
	URLs                                 []string
	StashIDs                             []StashID
	StudioID                             *string
	PerformerIDs                         []string
	TagIDs                               []string
	Cover                                []byte
}

// Genders is every gender the servers know, in Stash's vocabulary.
var Genders = []string{"FEMALE", "MALE", "TRANSGENDER_FEMALE", "TRANSGENDER_MALE", "INTERSEX", "NON_BINARY"}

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
	Details    string
	Director   string
	URLs       []string
	Tags       []string
	Studio     *Studio
	Performers []Performer
	StashIDs   []StashID
	Files      []File
}

// PictureOf is what Picture is asked for.
type PictureOf string

const (
	OfPerformer PictureOf = "performer"
	OfStudio    PictureOf = "studio"
)

// Studio carries its parent chain.
type Studio struct {
	ID       string
	Name     string
	StashIDs []StashID
	Parent   *Studio
}

type Performer struct {
	ID       string
	Name     string
	Gender   string // Stash's vocabulary: FEMALE, MALE, TRANSGENDER_FEMALE, ...
	StashIDs []StashID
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
	Codec    string
	Oshash   string
	Phash    string
}

// Capability is something a step needs that a backend may lack.
type Capability string

const (
	CapSetPhash      Capability = "set-phash"
	CapGalleries     Capability = "galleries"
	CapStudioParents Capability = "studio-parents"
	CapPreviews      Capability = "copy-previews"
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

// Folders are the folders of these server paths, each once, in order.
func Folders(files []string) []string {
	var out []string
	for _, f := range files {
		out = append(out, path.Dir(f))
	}
	slices.Sort(out)
	return slices.Compact(out)
}
