package steps

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
)

// Decision is what to do with a source file whose scene the destination
// has in another encode.
type Decision string

const (
	// Ask leaves both files alone until the config decides.
	Ask Decision = "ask"
	// KeepBoth brings the file over beside the destination's.
	KeepBoth Decision = "keep_both"
	// KeepDestination does without the source file: move mode quarantines
	// it once the destination's file has been checked.
	KeepDestination Decision = "keep_destination"
	// KeepSource replaces the destination's file with the source's: the old
	// one goes to the destination's quarantine.
	KeepSource Decision = "keep_source"
	// KeepBest is KeepSource or KeepDestination, whichever is better, and
	// Ask when that cannot be told. Only a default.
	KeepBest Decision = "keep_best"
)

// SameRules decide about the same scene in another encode.
type SameRules struct {
	// Default is KeepBest, Ask or KeepBoth.
	Default Decision
	// KeepBoth are source oshashes to bring over whatever Default says.
	KeepBoth []string
	// KeepSource are source oshashes that replace the destination's file.
	KeepSource []string
	// KeepDestination maps a source oshash to the oshash of the
	// destination's file that is kept in its place.
	KeepDestination map[string]string
}

// settle decides about s: what the config says about the file itself, then
// the default.
func (env *Env) settle(s *SameScene) {
	r, oshash := env.Same, s.Source.Oshash
	switch {
	case r.KeepDestination[oshash] != "":
		s.Decision, s.Kept = KeepDestination, r.KeepDestination[oshash]
	case slices.Contains(r.KeepBoth, oshash):
		s.Decision = KeepBoth
	case slices.Contains(r.KeepSource, oshash):
		s.Decision = KeepSource
	case r.Default == KeepBoth:
		s.Decision = KeepBoth
	case s.LooksOnly:
		s.Decision = Ask
		s.Problem = "not decided by itself: they look alike and are equally long, but share no stash-box id"
	case r.Default != KeepBest || s.Better == "" && !s.oneFile():
		s.Decision = Ask
	case s.PhashDistance < 0 || s.Source.Duration <= 0 || s.Destination.Duration <= 0:
		// The stash-box id alone may be a wrong match.
		s.Decision = Ask
		s.Problem = "not decided by itself: a phash or a duration is missing, so only the stash-box id says these are one scene"
	case s.Better == "source":
		s.Decision = KeepSource
	case s.Destination.Oshash == "":
		s.Decision = Ask
	default:
		s.Decision, s.Kept = KeepDestination, s.Destination.Oshash
	}
	if s.Decision == KeepSource && env.DstQuarantine == "" {
		s.Decision = Ask
		s.Problem = "set quarantine.destination_dir to have it replace the destination's"
	}
}

// oneFile says whether the two are in practice one file in two containers.
// Nothing tells which is better, and nothing is lost with either, so the
// destination's, already named and curated, stays.
func (s *SameScene) oneFile() bool {
	a, b := s.Source, s.Destination
	return a.Height > 0 && a.Height == b.Height && a.Codec != "" && a.Codec == b.Codec &&
		a.BitRate > 0 && b.BitRate > 0 && math.Abs(float64(a.BitRate-b.BitRate)) <= 0.01*float64(b.BitRate) &&
		math.Abs(a.Duration-b.Duration) <= 0.5 && s.PhashDistance >= 0 && s.PhashDistance <= 2
}

// oneEach lets one source file replace a destination file: of several, the
// best. The others wait for the next run, which compares them with it.
func oneEach(same map[string]*SameScene) {
	best := map[string]*SameScene{}
	var srcs []string
	for src := range same {
		srcs = append(srcs, src)
	}
	slices.Sort(srcs)
	wait := func(s *SameScene) {
		s.Decision, s.Problem = Ask, "a better file of the scene replaces the destination's in this run; the next run compares this one with it"
	}
	defer func() {
		// The file they would do without the source's for is leaving.
		for _, src := range srcs {
			if s := same[src]; s.Decision == KeepDestination && s.Problem == "" && best[s.Destination.Path] != nil {
				wait(s)
			}
		}
	}()
	for _, src := range srcs {
		s := same[src]
		if s.Decision != KeepSource {
			continue
		}
		other := best[s.Destination.Path]
		switch {
		case other == nil:
			best[s.Destination.Path] = s
		case preferred(s.Source, other.Source):
			wait(other)
			best[s.Destination.Path] = s
		default:
			wait(s)
		}
	}
}

// Encode is one file of a scene, for comparing it with another.
type Encode struct {
	Path   string `json:"path"`
	Oshash string `json:"oshash"`
	Size   int64  `json:"size"`
	Height int    `json:"height"`
	Codec  string `json:"codec,omitempty"`
	// BitRate is the file's, sound included, in bits per second.
	BitRate  int64   `json:"bit_rate"`
	Duration float64 `json:"duration"`
}

func encodeOf(f server.File, host string) Encode {
	e := Encode{Path: host, Oshash: f.Oshash, Size: f.Size, Height: f.Height, Codec: strings.ToLower(f.Codec), Duration: f.Duration}
	if f.Duration > 0 {
		e.BitRate = int64(float64(f.Size) * 8 / f.Duration)
	}
	return e
}

// SameScene is a source file whose scene the destination has in another
// encode, by stash-box id, duration and phash, or by the last two alone.
type SameScene struct {
	Decision    Decision `json:"decision"`
	Source      Encode   `json:"source"`
	Destination Encode   `json:"destination"`
	StashID     string   `json:"stash_id"`
	// LooksOnly means no stash-box id says these are one scene.
	LooksOnly bool `json:"looks_only,omitempty"`
	// PhashDistance is -1 when either file has no phash.
	PhashDistance int `json:"phash_distance"`
	// Better is "source", "destination" or empty when it cannot be told;
	// Why says what it was judged by.
	Better string `json:"better,omitempty"`
	Why    string `json:"why"`
	// DestinationScene is the id of the destination file's scene.
	DestinationScene string `json:"destination_scene,omitempty"`
	// New means the other file is not on the destination yet: it comes over
	// in this run.
	New bool `json:"new,omitempty"`
	// Kept is the oshash of the destination's file, when that one is kept.
	Kept string `json:"kept,omitempty"`
	// Problem says why nothing is decided, or a decision not carried out.
	Problem string `json:"problem,omitempty"`

	phash string
	row   plan.Row
	// with is the source path of the other file, when it is New.
	with string
}

// SceneID is the source scene the file belongs to.
func (s *SameScene) SceneID() string { return s.row.SceneID }

// maxPhashDistance is how many of a phash's 64 bits may differ between two
// encodes of one scene. The stash-box id already matches: this only rules
// out another cut under the same id.
const maxPhashDistance = 8

// Without a shared stash-box id the look and the length are all there is,
// so both must be known and nearly equal.
const (
	maxLookDistance = 2
	maxLookSeconds  = 1
)

// lookAlike says whether two files could be one scene though no stash-box id
// says so. When both have ids, those already say they are not.
func lookAlike(a, b server.File, aIDs, bIDs []server.StashID) bool {
	if len(aIDs) > 0 && len(bIDs) > 0 || a.Duration <= 0 || b.Duration <= 0 || math.Abs(a.Duration-b.Duration) > maxLookSeconds {
		return false
	}
	d := phashDistance(a.Phash, b.Phash)
	return d >= 0 && d <= maxLookDistance
}

// phashDistance is the number of differing bits, -1 when unknown.
func phashDistance(a, b string) int {
	x, err1 := strconv.ParseUint(a, 16, 64)
	y, err2 := strconv.ParseUint(b, 16, 64)
	if err1 != nil || err2 != nil {
		return -1
	}
	return bits.OnesCount64(x ^ y)
}

// better judges by resolution, then by bitrate, which compares only
// between files of one codec.
func better(src, dst Encode) (side, why string) {
	switch {
	case src.Height <= 0 || dst.Height <= 0:
		return "", "a resolution is unknown"
	case src.Height > dst.Height:
		return "source", "higher resolution"
	case dst.Height > src.Height:
		return "destination", "higher resolution"
	case src.Codec != dst.Codec:
		return "", "same resolution, different codecs"
	case float64(src.BitRate) > float64(dst.BitRate)*1.05:
		return "source", "higher bitrate"
	case float64(dst.BitRate) > float64(src.BitRate)*1.05:
		return "destination", "higher bitrate"
	}
	return "", "same resolution and about the same bitrate"
}

// sameScenes finds, for the rows the destination lacks, the destination's
// file of the same scene. The result is keyed by source path.
func (env *Env) sameScenes(ctx context.Context, rows []plan.Row, inputs []plan.Input) (map[string]*SameScene, error) {
	scenes := map[string]server.Scene{}
	for _, in := range inputs {
		scenes[in.Scene.ID] = in.Scene
	}
	var ids []string
	for _, r := range rows {
		for _, id := range scenes[r.SceneID].StashIDs {
			if !slices.Contains(ids, id.ID) {
				ids = append(ids, id.ID)
			}
		}
	}
	found := map[string][]server.Scene{}
	if len(ids) > 0 {
		var err error
		if found, err = env.Dst.ScenesByStashID(ctx, ids); err != nil {
			return nil, fmt.Errorf("destination scenes by stash-box id: %w", err)
		}
	}
	// Asked for at most once, when a file finds nothing by id.
	var library []server.Scene
	var lengths []float64
	for _, r := range rows {
		for _, f := range scenes[r.SceneID].Files {
			if f.Path == r.ServerPath && f.Duration > 0 && f.Phash != "" && !slices.Contains(lengths, f.Duration) {
				lengths = append(lengths, f.Duration)
			}
		}
	}
	loaded := false
	all := func() ([]server.Scene, error) {
		if loaded {
			return library, nil
		}
		var err error
		if library, err = env.Dst.ScenesLasting(ctx, lengths, maxLookSeconds); err != nil {
			return nil, fmt.Errorf("destination scenes by duration: %w", err)
		}
		loaded = true
		return library, nil
	}
	out := map[string]*SameScene{}
	step := env.progress("comparing with the destination's other encodes", len(rows))
	for _, r := range rows {
		step()
		sc := scenes[r.SceneID]
		i := slices.IndexFunc(sc.Files, func(f server.File) bool { return f.Path == r.ServerPath })
		if i < 0 {
			continue
		}
		file := sc.Files[i]
		file.Oshash = r.Oshash
		same, err := env.sameScene(ctx, r, file, sc.StashIDs, found, all)
		if err != nil {
			return nil, err
		}
		if same != nil {
			out[r.Src] = same
		}
	}
	oneEach(out)
	return out, nil
}

// candidate is a destination file to compare with; id is the stash-box id
// it shares, "" when it only looks alike.
type candidate struct {
	scene server.Scene
	file  server.File
	id    string
}

func byStashID(ids []server.StashID, found map[string][]server.Scene) []candidate {
	var out []candidate
	for _, id := range ids {
		for _, sc := range found[id.ID] {
			for _, f := range sc.Files {
				out = append(out, candidate{sc, f, id.ID})
			}
		}
	}
	return out
}

func byLook(src server.File, ids []server.StashID, all func() ([]server.Scene, error)) ([]candidate, error) {
	if src.Duration <= 0 || src.Phash == "" {
		return nil, nil
	}
	scenes, err := all()
	if err != nil {
		return nil, err
	}
	var out []candidate
	for _, sc := range scenes {
		for _, f := range sc.Files {
			if lookAlike(src, f, ids, sc.StashIDs) {
				out = append(out, candidate{sc, f, ""})
			}
		}
	}
	return out, nil
}

// sameScene is the destination's best match for one source file, or nil. A
// file with a keep_destination decision always gets an answer: when the
// file it names is not there, the source's copy may be the only one.
func (env *Env) sameScene(ctx context.Context, r plan.Row, src server.File, ids []server.StashID, found map[string][]server.Scene, all func() ([]server.Scene, error)) (*SameScene, error) {
	wanted := env.Same.KeepDestination[r.Oshash]
	var best *SameScene
	seen := map[string]bool{}
	// consider compares with one file; done means it is the one wanted.
	consider := func(sc server.Scene, f server.File, id string) (done bool, err error) {
		host := env.DstPaths.ToHost(f.Path)
		if seen[host] || env.inPassing(host) {
			return false, nil
		}
		seen[host] = true
		_, err = env.DstFS.Stat(ctx, host)
		if errors.Is(err, files.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if src.Duration > 0 && f.Duration > 0 && math.Abs(src.Duration-f.Duration) > env.Rules.DurationTolerance {
			env.logf("%s and %s share a stash-box id but not a duration; taken as different files", r.Src, host)
			return false, nil
		}
		distance := phashDistance(src.Phash, f.Phash)
		if distance > maxPhashDistance {
			env.logf("%s and %s share a stash-box id but do not look alike (phash distance %d); taken as different files", r.Src, host, distance)
			return false, nil
		}
		if f.Oshash == "" {
			// Cove gives small files none.
			if f.Oshash, err = files.Oshash(ctx, env.DstFS, host); err != nil {
				return false, err
			}
		}
		s := &SameScene{
			Source: encodeOf(src, r.Src), Destination: encodeOf(f, host), StashID: id, LooksOnly: id == "",
			PhashDistance: distance, DestinationScene: sc.ID, phash: src.Phash, row: r,
		}
		s.Better, s.Why = better(s.Source, s.Destination)
		done = wanted != "" && f.Oshash == wanted
		// The destination's best encode is the one to compare with.
		if done || best == nil || preferred(s.Destination, best.Destination) {
			best = s
		}
		return done, nil
	}
	search := func(cs []candidate) (done bool, err error) {
		for _, c := range cs {
			if done, err = consider(c.scene, c.file, c.id); err != nil || done {
				return done, err
			}
		}
		return false, nil
	}
	done, err := search(byStashID(ids, found))
	if err == nil && best == nil {
		var cs []candidate
		if cs, err = byLook(src, ids, all); err == nil {
			done, err = search(cs)
		}
	}
	if err != nil {
		return nil, err
	}
	if done {
		env.settle(best)
		return best, nil
	}
	if wanted == "" {
		if best != nil {
			env.settle(best)
		}
		return best, nil
	}
	if best == nil {
		best = &SameScene{Source: encodeOf(src, r.Src), PhashDistance: -1, row: r}
	}
	env.settle(best)
	best.Problem = "keep_destination names " + wanted + ", which is not a file of this scene on the destination"
	return best, nil
}

func preferred(a, b Encode) bool {
	side, _ := better(a, b)
	return side == "source"
}

func under(p, dir string) bool {
	return dir != "" && strings.HasPrefix(p, strings.TrimSuffix(path.Clean(dir), "/")+"/")
}

// inPassing says whether a destination path is in staging or a quarantine:
// its own, or the source's when one host holds both. A file there is on
// its way in or out and vouches for nothing, should the server scan it.
func (env *Env) inPassing(host string) bool {
	return under(host, env.Staging) || under(host, env.DstQuarantine) || env.SameHost && under(host, env.Quarantine)
}

// asideOnSource is the same for source paths, which are never selected.
func (env *Env) asideOnSource(host string) bool {
	return under(host, env.Quarantine) || env.SameHost && (under(host, env.DstQuarantine) || under(host, env.Staging))
}

// freeName is dst, or when that is taken on the destination, dst with the
// first " (2)", " (3)"... that is neither there nor in taken, the names of
// this run's files in lower case. The replan settles the final name.
func freeName(ctx context.Context, disk *files.Listings, taken map[string]bool, dst string) (string, error) {
	ext := path.Ext(dst)
	base := strings.TrimSuffix(dst, ext)
	name := dst
	for n := 2; ; n++ { // the first round tries dst itself
		problem, err := conflict(ctx, disk, name)
		if err != nil {
			return "", err
		}
		if problem == "" && (n == 2 || !taken[strings.ToLower(name)]) {
			return name, nil
		}
		name = fmt.Sprintf("%s (%d)%s", base, n, ext)
	}
}

// CheckKept checks the source files a keep_destination decision does
// without, so Quarantine may move them. Their bytes differ from the kept
// file's, so no checksum can vouch for them: the decision does, as long as
// the kept file is on the destination's disk and is still the one named.
func CheckKept(ctx context.Context, env *Env, same []SameScene) ([]Check, error) {
	var checks []Check
	onSrc, onDst := files.NewListings(env.SrcFS), files.NewListings(env.DstFS)
	step := env.progress("checking the files kept instead", len(same))
	for _, s := range same {
		step()
		if s.Decision != KeepDestination {
			continue
		}
		c := Check{Src: s.Source.Path, Dst: s.Destination.Path, Size: s.row.Size, Oshash: s.Source.Oshash,
			Instead: s.Kept, Problem: s.Problem}
		if c.Problem == "" {
			var err error
			// A dry run cannot look at a file that has yet to come over.
			if !s.New || env.Journal != nil {
				c.Dst, c.Problem, err = env.keptCopy(ctx, c.Instead)
			}
			if err == nil && c.Problem == "" {
				err = env.unchanged(ctx, onSrc, &c)
			}
			if err == nil && c.Problem == "" {
				var h string
				if h, err = files.Oshash(ctx, env.SrcFS, c.Src); err == nil && h != c.Oshash {
					c.Problem = "the source file has changed since the server hashed it"
				}
			}
			if err == nil && c.Problem == "" {
				err = env.sidecarTwins(ctx, onSrc, onDst, &c)
			}
			if err != nil {
				if fatal(ctx, err) {
					return checks, err
				}
				c.Problem = "cannot be checked: " + oneLine(err)
			}
		}
		checks = append(checks, c)
	}
	return checks, nil
}

// keptCopy finds the destination's file with this oshash on its disk and
// computes the oshash again there. problem says why it does not count.
func (env *Env) keptCopy(ctx context.Context, oshash string) (host, problem string, err error) {
	scenes, err := env.Dst.ScenesByOshash(ctx, []string{oshash})
	if err != nil {
		return "", "", fmt.Errorf("destination scenes: %w", err)
	}
	problem = "the destination no longer has the file kept in its place, " + oshash
	for _, f := range scenes[oshash].Files {
		p := env.DstPaths.ToHost(f.Path)
		if f.Oshash != oshash || env.inPassing(p) {
			continue
		}
		info, err := env.DstFS.Stat(ctx, p)
		if errors.Is(err, files.ErrNotExist) {
			problem = "the file kept in its place, " + p + ", is not on disk"
			continue
		}
		if err != nil {
			return "", "", err
		}
		h, err := files.Oshash(ctx, env.DstFS, p)
		if err != nil {
			return "", "", err
		}
		if h != oshash || info.Size != f.Size {
			problem = "the file kept in its place, " + p + ", has changed"
			continue
		}
		return p, "", nil
	}
	return "", problem, nil
}
