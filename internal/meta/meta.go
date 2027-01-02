// Package meta carries metadata to files that arrived on the destination:
// phashes from the source, Identify on the destination's stash-boxes, and
// the source's metadata where the boxes leave a scene without it. The
// source's curated titles, dates and URLs win over the boxes'.
package meta

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/text"
)

// Env is what the step works with.
type Env struct {
	Src, Dst server.Server
	// BoxOrder is the stash-box endpoints Identify tries first, in order;
	// the destination's other boxes follow.
	BoxOrder        []string
	ExcludeGenders  []string
	SkipMultipleTag string
	// UnidentifiedDir is the folder unnamed files live in; such a file gets
	// no metadata from the source.
	UnidentifiedDir string
	NoIdentify      bool
	Log             io.Writer

	// dressed are the performers and studios looked at for a picture.
	dressed map[string]bool
}

func (env *Env) logf(format string, args ...any) {
	if env.Log != nil {
		fmt.Fprintf(env.Log, format+"\n", args...)
	}
}

// Arrival is one file now on the destination, with the source scene it
// came from.
type Arrival struct {
	Oshash string
	Source server.Scene
}

// Match is a destination scene compared with its source scene.
type Match struct {
	SceneID string   `json:"scene_id"`
	Path    string   `json:"path"`
	Title   string   `json:"title"`
	Studio  string   `json:"studio"`
	Dst     []string `json:"destination_stash_ids"`
	Src     []string `json:"source_stash_ids"`
}

// Result is what Import did.
type Result struct {
	Phashes int `json:"phashes_copied"`
	// IdentifySkipped says why Identify did not run.
	IdentifySkipped string `json:"identify_skipped,omitempty"`
	Identified      int    `json:"identify_scenes"`
	// Copied: the source had a stash-box id the destination could not
	// match, so its metadata was copied. Filled: neither had an id and the
	// destination scene was blank. New: only the destination has an id.
	// Disagree: both have ids, none in common.
	Copied   []Match        `json:"copied"`
	Filled   []Match        `json:"filled"`
	New      []Match        `json:"new"`
	Disagree []Match        `json:"disagree"`
	Curated  map[string]int `json:"curated"`
	// Unfinished are the arrivals whose metadata did not all come over.
	Unfinished []Arrival `json:"-"`
	// Scenes are the destination scenes the arrivals belong to, after the
	// step.
	Scenes []server.Scene `json:"-"`
}

// tooMany failures in a row mean the server, not one video, is the problem.
const tooMany = 5

// failures collects the arrivals that failed while the others go on.
type failures struct {
	errs []error
	bad  map[string]bool
	row  int
}

// add notes how one arrival went, and reports whether to stop.
func (f *failures) add(ctx context.Context, a Arrival, what string, err error) bool {
	if err == nil {
		f.row = 0
		return false
	}
	f.errs = append(f.errs, fmt.Errorf("%s of %s: %w", what, firstPath(a.Source), err))
	f.bad[a.Oshash] = true
	f.row++
	return ctx.Err() != nil || f.row >= tooMany
}

// Import runs the whole step for the arrivals. One that fails does not stop
// the others: it is in Unfinished, and its error in the one returned. An error
// without a result is the whole step's.
func Import(ctx context.Context, env *Env, arrivals []Arrival) (*Result, error) {
	res := &Result{Curated: map[string]int{}, Unfinished: arrivals}
	if len(arrivals) == 0 {
		return res, nil
	}
	hashes := make([]string, len(arrivals))
	for i, a := range arrivals {
		hashes[i] = a.Oshash
	}
	dst, err := env.Dst.ScenesByOshash(ctx, hashes)
	if err != nil {
		return nil, err
	}
	if res.Phashes, err = copyPhashes(ctx, env, arrivals, dst); err != nil {
		return nil, err
	}
	if err := identify(ctx, env, dst, res); err != nil {
		return nil, err
	}
	if dst, err = env.Dst.ScenesByOshash(ctx, hashes); err != nil {
		return nil, err
	}
	fails := &failures{bad: map[string]bool{}}
	if stop, err := compare(ctx, env, arrivals, dst, res, fails); err != nil || stop {
		return res, errors.Join(append(fails.errs, err)...)
	}
	if dst, err = env.Dst.ScenesByOshash(ctx, hashes); err != nil {
		return nil, err
	}
	if curate(ctx, env, arrivals, dst, res, fails) {
		return res, errors.Join(fails.errs...)
	}
	if dst, err = env.Dst.ScenesByOshash(ctx, hashes); err != nil {
		return nil, err
	}
	res.Scenes = uniqueScenes(arrivals, dst)
	res.Unfinished = nil
	for _, a := range arrivals {
		if fails.bad[a.Oshash] {
			res.Unfinished = append(res.Unfinished, a)
		}
	}
	return res, errors.Join(fails.errs...)
}

func fileByOshash(sc server.Scene, h string) (server.File, bool) {
	for _, f := range sc.Files {
		if f.Oshash == h {
			return f, true
		}
	}
	return server.File{}, false
}

func uniqueScenes(arrivals []Arrival, dst map[string]server.Scene) []server.Scene {
	var out []server.Scene
	seen := map[string]bool{}
	for _, a := range arrivals {
		sc, ok := dst[a.Oshash]
		if ok && !seen[sc.ID] {
			seen[sc.ID] = true
			out = append(out, sc)
		}
	}
	return out
}

// copyPhashes gives each arrival the source's phash, so the destination
// need not compute it.
func copyPhashes(ctx context.Context, env *Env, arrivals []Arrival, dst map[string]server.Scene) (int, error) {
	if why, lacks := env.Dst.Lacks()[server.CapSetPhash]; lacks {
		env.logf("phashes: not copied: %s", why)
		return 0, nil
	}
	n := 0
	for _, a := range arrivals {
		df, ok := fileByOshash(dst[a.Oshash], a.Oshash)
		sf, _ := fileByOshash(a.Source, a.Oshash)
		if !ok || df.Phash != "" || sf.Phash == "" {
			continue
		}
		if err := env.Dst.SetPhash(ctx, df.ID, sf.Phash); err != nil {
			return n, fmt.Errorf("phash of %s: %w", df.Path, err)
		}
		n++
	}
	return n, nil
}

func identify(ctx context.Context, env *Env, dst map[string]server.Scene, res *Result) error {
	if env.NoIdentify {
		res.IdentifySkipped = "turned off"
		return nil
	}
	boxes, err := env.Dst.StashBoxes(ctx)
	if err != nil {
		return err
	}
	var sources []string
	for _, ep := range env.BoxOrder {
		if slices.ContainsFunc(boxes, func(b server.Box) bool { return b.Endpoint == ep }) {
			sources = append(sources, ep)
		}
	}
	for _, b := range boxes {
		if !slices.Contains(sources, b.Endpoint) {
			sources = append(sources, b.Endpoint)
		}
	}
	if len(sources) == 0 {
		res.IdentifySkipped = "the destination server has no stash-boxes set up"
		return nil
	}
	var ids []string
	for _, sc := range dst {
		if !slices.Contains(ids, sc.ID) {
			ids = append(ids, sc.ID)
		}
	}
	slices.Sort(ids)
	res.Identified = len(ids)
	env.logf("identify: %s on %s", text.Count(len(ids), "scene"), strings.Join(sources, ", "))
	return env.Dst.Identify(ctx, ids, server.IdentifyOptions{
		Sources: sources, ExcludeGenders: env.ExcludeGenders, SkipMultipleTag: env.SkipMultipleTag,
	})
}

func idSet(ids []server.StashID) []string {
	var out []string
	for _, s := range ids {
		if !slices.Contains(out, s.ID) {
			out = append(out, s.ID)
		}
	}
	slices.Sort(out)
	return out
}

// blank is a scene nobody could find by anything.
func blank(sc server.Scene) bool {
	return len(sc.StashIDs) == 0 && sc.Title == "" && sc.Studio == nil && len(sc.Performers) == 0
}

func (env *Env) unidentified(sc server.Scene) bool {
	for _, f := range sc.Files {
		if strings.Contains(f.Path, "/"+env.UnidentifiedDir+"/") {
			return true
		}
	}
	return false
}

// unclaimed is what an unnamed file can take from its source scene. Among the
// unnamed are the copies whose duration is off their stash-box scene: the id
// and all that came with it would be a false claim, who is in it is not.
func unclaimed(p server.Scene) server.Scene {
	if len(p.StashIDs) == 0 {
		return p
	}
	return server.Scene{Performers: p.Performers, Tags: p.Tags}
}

func compare(ctx context.Context, env *Env, arrivals []Arrival, dst map[string]server.Scene, res *Result, fails *failures) (stop bool, err error) {
	endpoints, err := endpointMap(ctx, env)
	if err != nil {
		return false, err
	}
	seen := map[string]bool{}
	for _, a := range arrivals {
		d, ok := dst[a.Oshash]
		if !ok || seen[d.ID] {
			continue
		}
		seen[d.ID] = true
		p := a.Source
		bs, ps := idSet(d.StashIDs), idSet(p.StashIDs)
		m := Match{SceneID: d.ID, Path: firstPath(d), Title: d.Title, Dst: bs, Src: ps}
		if d.Studio != nil {
			m.Studio = d.Studio.Name
		}
		switch {
		case env.unidentified(d):
			known := unclaimed(p)
			if !blank(d) || blank(known) {
				continue
			}
			if err := copyMeta(ctx, env, endpoints, d.ID, known); err != nil {
				if fails.add(ctx, a, "metadata", err) {
					return true, nil
				}
				continue
			}
			res.Filled = append(res.Filled, m.from(known))
		case len(ps) > 0 && len(bs) == 0:
			if err := copyMeta(ctx, env, endpoints, d.ID, p); err != nil {
				if fails.add(ctx, a, "metadata", err) {
					return true, nil
				}
				continue
			}
			res.Copied = append(res.Copied, m.from(p))
		case len(ps) > 0 && len(bs) > 0 && !slices.ContainsFunc(bs, func(id string) bool { return slices.Contains(ps, id) }):
			res.Disagree = append(res.Disagree, m)
		case len(bs) > 0 && len(ps) == 0:
			res.New = append(res.New, m)
		case blank(d) && !blank(p):
			if err := copyMeta(ctx, env, endpoints, d.ID, p); err != nil {
				if fails.add(ctx, a, "metadata", err) {
					return true, nil
				}
				continue
			}
			res.Filled = append(res.Filled, m.from(p))
		}
		fails.row = 0
	}
	env.logf("metadata: %d copied from the source, %d filled, %d newly identified, %d disagreeing with the source",
		len(res.Copied), len(res.Filled), len(res.New), len(res.Disagree))
	return false, nil
}

// from shows the metadata a match was given.
func (m Match) from(p server.Scene) Match {
	m.Title, m.Studio = p.Title, ""
	if p.Studio != nil {
		m.Studio = p.Studio.Name
	}
	return m
}

func firstPath(sc server.Scene) string {
	if len(sc.Files) > 0 {
		return sc.Files[0].Path
	}
	return ""
}

// endpointMap maps the source's stash-box endpoints to the destination's,
// by box name: the two servers may reach one box at different addresses.
func endpointMap(ctx context.Context, env *Env) (map[string]string, error) {
	src, err := env.Src.StashBoxes(ctx)
	if err != nil {
		return nil, err
	}
	dst, err := env.Dst.StashBoxes(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, s := range src {
		for _, d := range dst {
			if s.Name != "" && strings.EqualFold(s.Name, d.Name) {
				out[s.Endpoint] = d.Endpoint
			}
		}
	}
	return out, nil
}

func mapID(endpoints map[string]string, id server.StashID) server.StashID {
	if ep, ok := endpoints[id.Endpoint]; ok {
		id.Endpoint = ep
	}
	return id
}

func firstID(endpoints map[string]string, ids []server.StashID) *server.StashID {
	if len(ids) == 0 {
		return nil
	}
	id := mapID(endpoints, ids[0])
	return &id
}

// copyMeta gives a destination scene the source scene's metadata. Excluded
// genders are left out.
func copyMeta(ctx context.Context, env *Env, endpoints map[string]string, dstID string, p server.Scene) error {
	u := server.SceneUpdate{
		Title: &p.Title, Code: &p.Code, Details: &p.Details, Director: &p.Director, Date: &p.Date,
		URLs: append([]string{}, p.URLs...), StashIDs: []server.StashID{}, PerformerIDs: []string{}, TagIDs: []string{},
	}
	for _, id := range p.StashIDs {
		u.StashIDs = append(u.StashIDs, mapID(endpoints, id))
	}
	if p.Studio != nil {
		id, err := ensureStudio(ctx, env, endpoints, p.Studio)
		if err != nil {
			return err
		}
		u.StudioID = &id
	}
	for _, pf := range p.Performers {
		if slices.Contains(env.ExcludeGenders, pf.Gender) {
			continue
		}
		id, err := env.Dst.EnsurePerformer(ctx, pf.Name, pf.Gender, firstID(endpoints, pf.StashIDs))
		if err != nil {
			return err
		}
		env.dress(ctx, server.OfPerformer, pf.ID, id, firstID(endpoints, pf.StashIDs))
		u.PerformerIDs = append(u.PerformerIDs, id)
	}
	for _, t := range p.Tags {
		id, err := env.Dst.EnsureTag(ctx, t)
		if err != nil {
			return err
		}
		u.TagIDs = append(u.TagIDs, id)
	}
	if err := env.Dst.UpdateScene(ctx, dstID, u); err != nil {
		return err
	}
	// A cover is a nicety: one the source cannot hand over, or the
	// destination will not take, is no failure.
	if p.ID == "" {
		return nil
	}
	cover, err := env.Src.Cover(ctx, p.ID)
	if err != nil || !picture(cover) {
		return ctx.Err()
	}
	if err := env.Dst.UpdateScene(ctx, dstID, server.SceneUpdate{Cover: cover}); err != nil {
		env.logf("the cover of %s stays behind: %v", firstPath(p), err)
	}
	return ctx.Err()
}

// picture tells a cover from the drawing Stash serves for a scene without one.
func picture(b []byte) bool {
	return len(b) > 0 && strings.HasPrefix(http.DetectContentType(b), "image/")
}

// ensureStudio finds or creates the studio with its parent chain, top
// first, so the destination files it under the same brand as the source.
func ensureStudio(ctx context.Context, env *Env, endpoints map[string]string, st *server.Studio) (string, error) {
	parent := ""
	if st.Parent != nil {
		var err error
		if parent, err = ensureStudio(ctx, env, endpoints, st.Parent); err != nil {
			return "", err
		}
	}
	id, err := env.Dst.EnsureStudio(ctx, st.Name, firstID(endpoints, st.StashIDs), parent)
	if err == nil {
		env.dress(ctx, server.OfStudio, st.ID, id, nil)
	}
	return id, err
}

// dress gives a performer or studio without a picture one: from their
// stash-box entry where the destination can, else the source's. Like a cover,
// it is a nicety, so what fails is only said.
func (env *Env) dress(ctx context.Context, k server.PictureOf, srcID, dstID string, entry *server.StashID) {
	key := string(k) + " " + dstID
	if env.dressed[key] {
		return
	}
	if env.dressed == nil {
		env.dressed = map[string]bool{}
	}
	env.dressed[key] = true
	say := func(err error) {
		if err != nil {
			env.logf("the picture of %s: %v", key, err)
		}
	}
	has, err := env.Dst.Picture(ctx, k, dstID)
	if err != nil || len(has) > 0 {
		say(err)
		return
	}
	if k == server.OfPerformer && entry != nil && entry.ID != "" {
		say(env.Dst.FillPerformer(ctx, dstID, *entry))
		if has, err := env.Dst.Picture(ctx, k, dstID); err != nil || len(has) > 0 {
			say(err)
			return
		}
	}
	b, err := env.Src.Picture(ctx, k, srcID)
	if err != nil || !picture(b) {
		say(err)
		return
	}
	say(env.Dst.SetPicture(ctx, k, dstID, b))
}

var formatSuffix = regexp.MustCompile(`(?i)[\s\-_.(\[]*\b(4k|uhd|full ?hd|hd|sd|1080p|720p|2160p|mp4|wmv|mov|avi|m4v)\b[\])]*\s*$`)

// stripFormat removes trailing format words ("- 1080p", "[4K]") for
// comparing titles.
func stripFormat(t string) string {
	for {
		next := strings.TrimSpace(formatSuffix.ReplaceAllString(t, ""))
		if next == t {
			return plan.Fold(t)
		}
		t = next
	}
}

// curate makes the source's curated title and date win, and adds its URLs,
// unless the two sides name different stash-box scenes. Unnamed files are
// left alone, as in compare.
func curate(ctx context.Context, env *Env, arrivals []Arrival, dst map[string]server.Scene, res *Result, fails *failures) (stop bool) {
	seen := map[string]bool{}
	for _, a := range arrivals {
		s, ok := dst[a.Oshash]
		if !ok || seen[s.ID] {
			continue
		}
		seen[s.ID] = true
		if env.unidentified(s) {
			continue
		}
		p := a.Source
		bs, ps := idSet(s.StashIDs), idSet(p.StashIDs)
		if len(bs) > 0 && len(ps) > 0 && !slices.ContainsFunc(bs, func(id string) bool { return slices.Contains(ps, id) }) {
			continue
		}
		var u server.SceneUpdate
		if p.Title != "" && p.Title != s.Title && !strings.Contains(p.Title, "??") && !strings.ContainsRune(p.Title, utf8.RuneError) {
			same := s.Title != "" && stripFormat(p.Title) == stripFormat(s.Title) && utf8.RuneCountInString(s.Title) <= utf8.RuneCountInString(p.Title)
			if !same {
				u.Title = &p.Title
				res.Curated["title"]++
			}
		}
		if p.Date != "" && p.Date != s.Date {
			u.Date = &p.Date
			res.Curated["date"]++
		}
		urls := slices.Clone(s.URLs)
		for _, x := range p.URLs {
			if !slices.Contains(urls, x) {
				urls = append(urls, x)
			}
		}
		if len(urls) != len(s.URLs) {
			u.URLs = urls
			res.Curated["urls"]++
		}
		if u.Title != nil || u.Date != nil || u.URLs != nil {
			if fails.add(ctx, a, "title, date and links", env.Dst.UpdateScene(ctx, s.ID, u)) {
				return true
			}
		}
	}
	return false
}
