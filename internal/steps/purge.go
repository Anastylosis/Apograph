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
		t, err := time.Parse(DayLayout, e.Name)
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
		out = append(out, found{p, e.Size})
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
}

// PlanPurge checks each file of a quarantine day again before it may go:
// the destination must still have a file with its oshash, on disk, at its
// size. A file another encode stands in for goes by that one, named in the
// record beside it. Copies deleted from the destination since the file was quarantined
// keep the file. Subtitles follow their video.
func PlanPurge(ctx context.Context, env *Env, dayDir string) ([]Doomed, error) {
	all, err := walkAll(ctx, env.SrcFS, dayDir)
	if err != nil {
		return nil, err
	}
	byDir := map[string][]files.Info{}
	for _, f := range all {
		d := path.Dir(f.Path)
		byDir[d] = append(byDir[d], files.Info{Name: path.Base(f.Path), Size: f.Size})
	}
	sidecarOf := map[string]string{}
	for _, f := range all {
		// Only a video owns subtitles: a.en.srt is not a.srt's.
		if isSubtitle(f.Path) || isRecord(f.Path) {
			continue
		}
		if slices.ContainsFunc(all, func(g found) bool { return g.Path == f.Path+recordSuffix }) {
			sidecarOf[f.Path+recordSuffix] = f.Path
		}
		for _, suffix := range files.Sidecars(byDir[path.Dir(f.Path)], f.Path) {
			sidecarOf[files.WithSuffix(f.Path, suffix)] = f.Path
		}
	}
	out := make([]Doomed, len(all))
	hashOf := map[string]string{}
	var hashes []string
	for i, f := range all {
		out[i] = Doomed{Path: f.Path, Size: f.Size, Of: sidecarOf[f.Path]}
		// A record whose file is gone has nothing left to say.
		if out[i].Of != "" || isRecord(f.Path) {
			continue
		}
		h, err := files.Oshash(ctx, env.SrcFS, f.Path)
		if err != nil {
			if fatal(ctx, err) {
				return nil, fmt.Errorf("oshash of %s: %w", f.Path, err)
			}
			out[i].Problem = "cannot be checked: " + oneLine(err)
			continue
		}
		hashOf[f.Path] = h
		if !slices.Contains(hashes, h) {
			hashes = append(hashes, h)
		}
	}
	have, err := env.Dst.OshashPaths(ctx, hashes)
	if err != nil {
		return nil, fmt.Errorf("destination fingerprints: %w", err)
	}
	for i := range out {
		d := &out[i]
		if d.Of != "" || d.Problem != "" || isRecord(d.Path) {
			continue
		}
		paths, ok := have[hashOf[d.Path]]
		if d.Problem, err = env.standIn(ctx, d, paths, ok); err != nil {
			if fatal(ctx, err) {
				return nil, err
			}
			d.Problem = "cannot be checked: " + oneLine(err)
		}
	}
	verdict := map[string]string{}
	for _, d := range out {
		if d.Of == "" {
			verdict[d.Path] = d.Problem
		}
	}
	for i := range out {
		d := &out[i]
		if d.Of == "" {
			continue
		}
		if problem, ok := verdict[d.Of]; !ok || problem != "" {
			d.Problem = "its video stays"
		}
	}
	return out, nil
}

// standIn says why nothing on the destination stands in for d any more; ""
// when something does: the encode its record names, or its own copy at one
// of paths. known says whether the destination server knows d's oshash.
func (env *Env) standIn(ctx context.Context, d *Doomed, paths []string, known bool) (string, error) {
	rec, err := readRecord(ctx, env.SrcFS, d.Path)
	if err != nil {
		return "", err
	}
	problem := "the destination no longer has a file with this oshash"
	if rec.Kept != "" {
		if _, problem, err = env.keptCopy(ctx, rec.Kept); err != nil {
			return "", err
		}
		if problem == "" && rec.Scene != "" {
			// The scene's metadata must have gone with the file, or this one
			// may be the only thing left to tie it to.
			found, err := env.Dst.ScenesByOshash(ctx, []string{rec.Kept})
			if err != nil {
				return "", err
			}
			sc := found[rec.Kept]
			if sc.ID != rec.Scene && !slices.ContainsFunc(sc.StashIDs, func(id server.StashID) bool { return id.ID == rec.StashID }) {
				problem = "the file that replaced it is not on its scene, " + rec.Scene
			}
		}
		if problem == "" {
			return "", nil
		}
	}
	if !known {
		return problem, nil
	}
	return env.onDisk1(ctx, paths, d.Size)
}

func isSubtitle(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".srt", ".vtt", ".ass", ".ssa":
		return true
	}
	return false
}

// onDisk1 says why none of the destination's server paths is a file of size
// on its disk; "" when one is.
func (env *Env) onDisk1(ctx context.Context, paths []string, size int64) (string, error) {
	if len(paths) == 0 {
		return "the destination server lists no path for its copy", nil
	}
	problem := ""
	for _, p := range paths {
		host := env.DstPaths.ToHost(p)
		if env.inPassing(host) {
			// The destination server sees the quarantine itself: that is no copy.
			problem = "the destination's only copy is in the quarantine or in staging"
			continue
		}
		info, err := env.DstFS.Stat(ctx, host)
		switch {
		case errors.Is(err, files.ErrNotExist):
			problem = "the destination's copy " + host + " is not on disk"
		case err != nil:
			return "", err
		case info.Size != size:
			problem = fmt.Sprintf("the destination's copy %s is %d bytes, this file %d", host, info.Size, size)
		default:
			return "", nil
		}
	}
	return problem, nil
}

// Purge deletes the files PlanPurge cleared, then the folders of dayDir
// left empty, dayDir included. Deleting is not journaled: it cannot be
// undone.
func Purge(ctx context.Context, env *Env, dayDir string, doomed []Doomed) (Quarantined, error) {
	var q Quarantined
	var errs []error
	for _, d := range doomed {
		if d.Problem != "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return q, err
		}
		if err := env.SrcFS.Remove(ctx, d.Path); err != nil {
			errs = append(errs, err)
			continue
		}
		if isRecord(d.Path) {
			continue
		}
		q.Files++
		q.Bytes += d.Size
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

	rec      record
	restored bool
}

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
		out[i] = Restoring{From: f.Path, To: to}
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
	out := []found{{from, info.Size}}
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
				out = append(out, found{sc, e.Size})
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
		if d := path.Dir(r.To); !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	removeEmptyDirs(ctx, env.SrcFS, dayDir)
	sort.Strings(dirs)
	return dirs, errors.Join(errs...)
}
