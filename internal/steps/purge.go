package steps

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/server"
)

// DayLayout names a quarantine day's folder.
const DayLayout = "2006-01-02"

// Day is one day's folder in the quarantine.
type Day struct {
	Day   string `json:"day"`
	Path  string `json:"path"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
	// Due means it is older than quarantine.days, so purge deletes it.
	Due bool `json:"due"`
}

// Days lists the quarantine's day folders, oldest first. Anything else in
// dir is left out.
func Days(ctx context.Context, fs files.FS, dir string, keep int, now time.Time) ([]Day, error) {
	entries, err := fs.ReadDir(ctx, dir)
	if errors.Is(err, files.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	today, _ := time.Parse(DayLayout, now.Format(DayLayout))
	var out []Day
	for _, e := range entries {
		t, err := ParseDay(e.Name)
		if !e.IsDir || err != nil {
			continue
		}
		d := Day{Day: e.Name, Path: path.Join(dir, e.Name), Due: !t.AddDate(0, 0, keep).After(today)}
		found, err := walkAll(ctx, fs, d.Path)
		if err != nil {
			return nil, err
		}
		for _, f := range found {
			if isRecord(f.Path) {
				continue
			}
			d.Files++
			d.Bytes += f.Size
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day < out[j].Day })
	return out, nil
}

// found is a file below a folder.
type found struct {
	Path string
	Size int64
	Time time.Time
}

// walkAll lists every file below dir, sorted.
func walkAll(ctx context.Context, fs files.FS, dir string) ([]found, error) {
	entries, err := fs.ReadDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	var out []found
	for _, e := range entries {
		p := path.Join(dir, e.Name)
		if e.IsDir {
			sub, err := walkAll(ctx, fs, p)
			if err != nil {
				return nil, err
			}
			out = append(out, sub...)
			continue
		}
		out = append(out, found{p, e.Size, e.ModTime})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// Doomed is a quarantined file purge would delete, or keeps with a reason.
type Doomed struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	// Of is the video a subtitle file goes with.
	Of      string `json:"sidecar_of,omitempty"`
	Problem string `json:"problem,omitempty"`
	// SupersededBy is the destination file that stands in for this one
	// since a better encode replaced its copy there.
	SupersededBy string `json:"superseded_by,omitempty"`

	// at is the destination file that stands in for it.
	at string
}

// Replacement is a file in the destination's quarantine and the encode
// that replaced it, from the record beside it.
type Replacement struct {
	Kept string `json:"kept_oshash"`
	Path string `json:"kept_path"`
}

// Replacements are the destination quarantine's replaced files, by their
// own oshash.
type Replacements map[string]Replacement

// ReadReplacements reads the records of every day of the destination's
// quarantine, env being its view. A record written before it named the
// replaced file's oshash has it computed again.
func ReadReplacements(ctx context.Context, env *Env) (Replacements, error) {
	out := Replacements{}
	if env.Quarantine == "" {
		return out, nil
	}
	all, err := walkAll(ctx, env.SrcFS, env.Quarantine)
	if errors.Is(err, files.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, f := range all {
		if !isRecord(f.Path) {
			continue
		}
		replaced := strings.TrimSuffix(f.Path, recordSuffix)
		rec, err := readRecord(ctx, env.SrcFS, replaced)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		h := rec.Replaced
		if h == "" {
			if h, err = files.Oshash(ctx, env.SrcFS, replaced); errors.Is(err, files.ErrNotExist) {
				continue
			} else if err != nil {
				return nil, fmt.Errorf("oshash of %s: %w", replaced, err)
			}
		}
		if rec.Kept != "" && h != rec.Kept {
			out[h] = Replacement{Kept: rec.Kept, Path: rec.Path}
		}
	}
	return out, nil
}

// PlanPurge checks each file of a quarantine day again before it may go:
// the destination must still have a file with its oshash, on disk, at its
// size. A file another encode stands in for goes by that one, named in the
// record beside it. When the destination's copy was itself replaced by a
// better encode, reps leads to that one, which must be there. Copies
// deleted from the destination since the file was quarantined keep the
// file. Subtitles follow their video, unless the destination has lost its
// copy of one.
func PlanPurge(ctx context.Context, env *Env, dayDir string, reps Replacements) ([]Doomed, error) {
	all, err := walkAll(ctx, env.SrcFS, dayDir)
	if err != nil {
		return nil, err
	}
	sidecarOf, records := owners(all)
	out := make([]Doomed, len(all))
	var videos []int
	for i, f := range all {
		out[i] = Doomed{Path: f.Path, Size: f.Size, Of: sidecarOf[f.Path]}
		// A record whose file is gone has nothing left to say.
		if out[i].Of == "" && !isRecord(f.Path) {
			videos = append(videos, i)
		}
	}
	hashOf, err := env.purgeHashes(ctx, out, videos)
	if err != nil {
		return nil, err
	}
	var hashes []string
	seen := map[string]bool{}
	for _, i := range videos {
		if h := hashOf[i]; h != "" && !seen[h] {
			seen[h] = true
			hashes = append(hashes, h)
		}
	}
	have, err := env.Dst.OshashPaths(ctx, hashes)
	if err != nil {
		return nil, fmt.Errorf("destination fingerprints: %w", err)
	}
	var lacking []string
	for _, h := range hashes {
		if _, ok := have[h]; !ok {
			lacking = append(lacking, h)
		}
	}
	held, err := server.Held(ctx, env.Dst, lacking)
	if err != nil {
		return nil, fmt.Errorf("destination fingerprints: %w", err)
	}
	disk := files.NewListings(env.DstFS)
	var dirs []string
	for _, paths := range have {
		for _, p := range paths {
			if d := path.Dir(env.DstPaths.ToHost(p)); !seen[d] {
				seen[d] = true
				dirs = append(dirs, d)
			}
		}
	}
	disk.Prime(ctx, dirs, lookers, env.progress("purge: listing the destination's folders", len(dirs)))
	step := env.progress("purge: checking the destination's copies", len(videos))
	err = each(ctx, lookers, len(videos), func(k int) error {
		defer step()
		d := &out[videos[k]]
		if d.Problem != "" {
			return nil
		}
		paths, ok := have[hashOf[videos[k]]]
		c := standing{d: d, oshash: hashOf[videos[k]], paths: paths, known: ok, record: records[d.Path+recordSuffix]}
		if at := held[c.oshash]; len(at) > 0 {
			c.held = env.DstPaths.ToHost(at[0])
		}
		var err error
		if d.Problem, err = env.standIn(ctx, disk, c, reps); err != nil {
			if fatal(ctx, err) {
				return err
			}
			d.Problem = "cannot be checked: " + oneLine(err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, env.judgeSidecars(ctx, disk, out)
}

// judgeSidecars gives what goes with a video its verdict: it stays when the
// video does, and a subtitle from the source also when its twin beside the
// destination's copy is gone. One in the destination's own quarantine is
// there because the new file has another by its name.
func (env *Env) judgeSidecars(ctx context.Context, onDst *files.Listings, out []Doomed) error {
	videos := map[string]Doomed{}
	var subtitles []*Doomed
	for _, d := range out {
		if d.Of == "" {
			videos[d.Path] = d
		}
	}
	for i := range out {
		d := &out[i]
		if d.Of == "" {
			continue
		}
		if v, ok := videos[d.Of]; !ok || v.Problem != "" {
			d.Problem = "its video stays"
		} else if isSubtitle(d.Path) && env.quarantineSide() == "source" {
			subtitles = append(subtitles, d)
		}
	}
	onSrc := files.NewListings(env.SrcFS)
	return each(ctx, lookers, len(subtitles), func(i int) error {
		d := subtitles[i]
		twin := files.WithSuffix(videos[d.Of].at, strings.TrimPrefix(d.Path, files.WithSuffix(d.Of, "")))
		same, err := env.sameBytes(ctx, onSrc, onDst, d.Path, twin)
		switch {
		case err != nil && fatal(ctx, err):
			return err
		case err != nil:
			d.Problem = "cannot be checked: " + oneLine(err)
		case !same:
			d.Problem = "the destination no longer has this subtitle as " + twin
		}
		return nil
	})
}

// owners maps each subtitle and record of a quarantine day to its video,
// and gives the records there.
func owners(all []found) (sidecarOf map[string]string, records map[string]bool) {
	byDir := map[string][]files.Info{}
	records = map[string]bool{}
	for _, f := range all {
		d := path.Dir(f.Path)
		byDir[d] = append(byDir[d], files.Info{Name: path.Base(f.Path), Size: f.Size})
		if isRecord(f.Path) {
			records[f.Path] = true
		}
	}
	sidecarOf = map[string]string{}
	for _, f := range all {
		// Only a video owns subtitles: a.en.srt is not a.srt's.
		if isSubtitle(f.Path) || isRecord(f.Path) {
			continue
		}
		if records[f.Path+recordSuffix] {
			sidecarOf[f.Path+recordSuffix] = f.Path
		}
		for _, suffix := range files.Sidecars(byDir[path.Dir(f.Path)], f.Path) {
			sidecarOf[files.WithSuffix(f.Path, suffix)] = f.Path
		}
	}
	return sidecarOf, records
}

// purgeHashes reads the oshash of out's videos, several at a time. One that
// cannot be read gets a problem instead.
func (env *Env) purgeHashes(ctx context.Context, out []Doomed, videos []int) ([]string, error) {
	hashOf := make([]string, len(out))
	step := env.progress("purge: reading oshashes", len(videos))
	err := each(ctx, lookers, len(videos), func(k int) error {
		defer step()
		i := videos[k]
		h, err := files.Oshash(ctx, env.SrcFS, out[i].Path)
		if err != nil {
			if fatal(ctx, err) {
				return fmt.Errorf("oshash of %s: %w", out[i].Path, err)
			}
			out[i].Problem = "cannot be checked: " + oneLine(err)
		}
		hashOf[i] = h
		return nil
	})
	return hashOf, err
}

// standing is a quarantined video and what the destination has of it.
type standing struct {
	d      *Doomed
	oshash string
	// paths are the destination's server paths with its oshash; known says
	// whether the destination server knows the oshash at all.
	paths  []string
	known  bool
	record bool
	// held is the destination's copy that config.ignore leaves out.
	held string
}

// standIn says why nothing on the destination stands in for c's file any
// more; "" when something does: the encode its record names, its own copy
// at one of its paths, or the encode that replaced either.
func (env *Env) standIn(ctx context.Context, disk *files.Listings, c standing, reps Replacements) (string, error) {
	var rec record
	if c.record {
		var err error
		if rec, err = readRecord(ctx, env.SrcFS, c.d.Path); err != nil {
			return "", err
		}
	}
	problem := "the destination no longer has a file with this oshash"
	from := c.oshash
	if rec.Kept != "" {
		var err error
		if c.d.at, problem, err = env.keptCopy(ctx, rec.Kept); err != nil {
			return "", err
		}
		if problem == "" {
			if problem, err = env.onScene(ctx, rec.Kept, rec); err != nil || problem == "" {
				return problem, err
			}
		}
		from = rec.Kept
	}
	if c.known {
		var err error
		if c.d.at, problem, err = env.onDisk1(ctx, disk, c.paths, c.d.Size); err != nil || problem == "" {
			return problem, err
		}
	}
	host, kept, err := env.follow(ctx, from, reps)
	if err != nil {
		return "", err
	}
	if host == "" {
		if c.held != "" && rec.Kept == "" {
			problem = "the destination's only copy, " + c.held + ", is held by another tool (config ignore)"
		}
		return problem, nil
	}
	if p, err := env.onScene(ctx, kept, rec); err != nil || p != "" {
		return p, err
	}
	c.d.SupersededBy, c.d.at = host, host
	return "", nil
}

// onScene says why the destination file with oshash kept is not on the
// curated scene rec names, when rec names one. The scene's metadata must
// have gone with the file, or the replaced one may be the only thing left
// to tie it to.
func (env *Env) onScene(ctx context.Context, kept string, rec record) (string, error) {
	if rec.Scene == "" {
		return "", nil
	}
	found, err := env.Dst.ScenesByOshash(ctx, []string{kept})
	if err != nil {
		return "", err
	}
	sc := found[kept]
	if sc.ID != rec.Scene && !slices.ContainsFunc(sc.StashIDs, func(id server.StashID) bool { return id.ID == rec.StashID }) {
		return "the file that replaced it is not on its scene, " + rec.Scene, nil
	}
	return "", nil
}

// follow goes from the oshash of a destination file along the replacements
// to the encode that stands in for it now, and gives its host path and
// oshash; "" when the chain leads nowhere that is on disk.
func (env *Env) follow(ctx context.Context, oshash string, reps Replacements) (host, kept string, err error) {
	seen := map[string]bool{}
	for {
		r, ok := reps[oshash]
		if !ok || seen[oshash] {
			return "", "", nil
		}
		seen[oshash] = true
		host, problem, err := env.keptCopy(ctx, r.Kept)
		if err != nil {
			return "", "", err
		}
		if problem == "" {
			return host, r.Kept, nil
		}
		oshash = r.Kept
	}
}

func isSubtitle(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".srt", ".vtt", ".ass", ".ssa":
		return true
	}
	return false
}

// onDisk1 finds the one of the destination's server paths that is a file of
// size on its disk, or says why none is.
func (env *Env) onDisk1(ctx context.Context, disk *files.Listings, paths []string, size int64) (at, problem string, err error) {
	if len(paths) == 0 {
		return "", "the destination server lists no path for its copy", nil
	}
	for _, p := range paths {
		host := env.DstPaths.ToHost(p)
		if env.inPassing(host) {
			// The destination server sees the quarantine itself: that is no copy.
			problem = "the destination's only copy is in the quarantine or in staging"
			continue
		}
		info, err := disk.Stat(ctx, host)
		switch {
		case errors.Is(err, files.ErrNotExist):
			problem = "the destination's copy " + host + " is not on disk"
		case err != nil:
			return "", "", err
		case info.Size != size:
			problem = fmt.Sprintf("the destination's copy %s is %d bytes, this file %d", host, info.Size, size)
		default:
			return host, "", nil
		}
	}
	return "", problem, nil
}

// Purge deletes the files PlanPurge cleared, then the folders of dayDir
// left empty, dayDir included. Deleting is not journaled: it cannot be
// undone.
func Purge(ctx context.Context, env *Env, dayDir string, doomed []Doomed) (Quarantined, error) {
	var q Quarantined
	var errs []error
	going := slices.DeleteFunc(slices.Clone(doomed), func(d Doomed) bool { return d.Problem != "" })
	n := 0
	for group := range slices.Chunk(going, groupFiles) {
		acts := make([]files.Act, len(group))
		for i, d := range group {
			acts[i] = files.Act{Op: files.ActRemove, From: d.Path}
		}
		for i, err := range files.Group(ctx, env.SrcFS, acts) {
			d := group[i]
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if !isRecord(d.Path) {
				q.Files++
				q.Bytes += d.Size
			}
		}
		if err := ctx.Err(); err != nil {
			return q, errors.Join(append(errs, err)...)
		}
		n += len(group)
		env.logf("purge: %d/%d", n, len(going))
	}
	removeEmptyDirs(ctx, env.SrcFS, dayDir)
	return q, errors.Join(errs...)
}

// removeEmptyDirs removes the empty folders below dir, deepest first, and
// dir itself if it ends up empty.
func removeEmptyDirs(ctx context.Context, fs files.FS, dir string) bool {
	entries, err := fs.ReadDir(ctx, dir)
	if err != nil {
		return false
	}
	empty := true
	for _, e := range entries {
		if !e.IsDir || !removeEmptyDirs(ctx, fs, path.Join(dir, e.Name)) {
			empty = false
		}
	}
	return empty && fs.Remove(ctx, dir) == nil
}

// Restoring is a quarantined file going back where it came from.
type Restoring struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Problem string `json:"problem,omitempty"`
	// Size and Time are the file's, as it lies in the quarantine.
	Size int64     `json:"-"`
	Time time.Time `json:"-"`

	rec      record
	restored bool
}

// Same says whether r and o are one file going back to one place, with one
// scene to join there.
func (r Restoring) Same(o Restoring) bool {
	return r.From == o.From && r.To == o.To && r.Problem == o.Problem && r.Size == o.Size && r.Time.Equal(o.Time) && r.rec == o.rec
}

// Restored says whether Restore moved it back.
func (r Restoring) Restored() bool { return r.restored }

// Rejoins is the destination scene the file is put back on, if any.
func (r Restoring) Rejoins() string { return r.rec.Scene }

// PlanRestore lists the files below from, a day folder or a folder in one,
// with where each came from. A name taken since is a problem.
func PlanRestore(ctx context.Context, fs files.FS, dayDir, from string) ([]Restoring, error) {
	all, err := restoring(ctx, fs, from)
	if err != nil {
		return nil, err
	}
	all = slices.DeleteFunc(all, func(f found) bool { return isRecord(f.Path) })
	out := make([]Restoring, len(all))
	for i, f := range all {
		to := "/" + strings.TrimPrefix(strings.TrimPrefix(f.Path, dayDir), "/")
		out[i] = Restoring{From: f.Path, To: to, Size: f.Size, Time: f.Time}
		if out[i].rec, err = readRecord(ctx, fs, f.Path); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path+recordSuffix, err)
		}
		if err := files.Taken(ctx, fs, to, ""); errors.Is(err, files.ErrExist) {
			out[i].Problem = err.Error()
		} else if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// restoring is every file below from, or from alone with its subtitles when
// it is a file.
func restoring(ctx context.Context, fs files.FS, from string) ([]found, error) {
	info, err := fs.Stat(ctx, from)
	if err != nil {
		return nil, err
	}
	if info.IsDir {
		return walkAll(ctx, fs, from)
	}
	out := []found{{from, info.Size, info.ModTime}}
	if isSubtitle(from) {
		return out, nil
	}
	entries, err := fs.ReadDir(ctx, path.Dir(from))
	if err != nil {
		return nil, err
	}
	for _, suffix := range files.Sidecars(entries, from) {
		sc := files.WithSuffix(from, suffix)
		for _, e := range entries {
			if e.Name == path.Base(sc) {
				out = append(out, found{sc, e.Size, e.ModTime})
			}
		}
	}
	return out, nil
}

// Restore moves the files back, journaled, and removes the quarantine
// folders it empties. It returns the folders the files went back to.
func Restore(ctx context.Context, env *Env, dayDir string, rs []Restoring) ([]string, error) {
	var dirs []string
	var errs []error
	for i := range rs {
		r := &rs[i]
		if r.Problem != "" {
			continue
		}
		if err := env.Journal.Move(ctx, env.quarantineSide(), env.SrcFS, r.From, r.To); err != nil {
			errs = append(errs, err)
			if ctx.Err() != nil || errors.Is(err, files.ErrHalfDone) {
				break
			}
			continue
		}
		r.restored = true
		if err := env.SrcFS.Remove(ctx, r.From+recordSuffix); err != nil && !errors.Is(err, files.ErrNotExist) {
			errs = append(errs, err)
		}
		if env.quarantineSide() == "source" && !isSubtitle(r.To) {
			if err := env.noteRestored(ctx, r.To); err != nil {
				errs = append(errs, err)
				if stops(ctx, err) {
					break
				}
			}
		}
		if d := path.Dir(r.To); !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	removeEmptyDirs(ctx, env.SrcFS, dayDir)
	sort.Strings(dirs)
	return dirs, errors.Join(errs...)
}
