package steps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
)

// record sits beside a quarantined file that another encode stands in for,
// so purge knows which file must still be there.
type record struct {
	Kept string `json:"kept_oshash"`
	Path string `json:"kept_path"`
}

const recordSuffix = ".apograph-kept.json"

// IsRecord says whether a quarantined path is such a record.
func IsRecord(p string) bool { return isRecord(p) }

func isRecord(p string) bool { return strings.HasSuffix(p, recordSuffix) }

func (env *Env) writeRecord(ctx context.Context, side string, fs files.FS, quarantined string, r record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return env.Journal.Write(ctx, side, fs, quarantined+recordSuffix, append(b, '\n'))
}

func readRecord(ctx context.Context, fs files.FS, quarantined string) (record, error) {
	var r record
	b, err := fs.ReadFile(ctx, quarantined+recordSuffix)
	if errors.Is(err, files.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

// DestinationQuarantine is env turned to the destination's own quarantine,
// where replaced files go: listing, purging and restoring work on it as
// they do on the source's.
func (env *Env) DestinationQuarantine() (*Env, error) {
	fs, ok := env.DstFS.(files.Streamer)
	if !ok {
		return nil, errors.New("the destination host cannot run commands")
	}
	d := *env
	d.Src, d.SrcFS, d.SrcPaths, d.Quarantine = env.Dst, fs, env.DstPaths, env.DstQuarantine
	d.side = "destination"
	return &d, nil
}

func (env *Env) quarantineSide() string {
	if env.side != "" {
		return env.side
	}
	return "source"
}

// swapOut checks the staged copy of an item that replaces a file, then
// moves that file into the destination's quarantine. The checksum comes
// first: until the new file is known to be whole, the old one stays.
func (env *Env) swapOut(ctx context.Context, it *Item) error {
	old := it.Replaces.Destination
	dst, ok := env.DstFS.(files.Runner)
	if !ok {
		return errors.New("the destination host cannot run sha256sum")
	}
	ours, err := sha256(ctx, env.SrcFS, nil, it.Src)
	if err != nil {
		return err
	}
	theirs, err := sha256(ctx, dst, nil, it.Staged)
	if err != nil {
		return err
	}
	if ours != theirs {
		// Staging is Apograph's own; the next run copies the file afresh.
		return errors.Join(fmt.Errorf("the copy of %s does not match it; %s stays", it.Src, old.Path), env.DstFS.Remove(ctx, it.Staged))
	}
	h, err := files.Oshash(ctx, env.DstFS, old.Path)
	if err != nil {
		return err
	}
	if h != old.Oshash {
		return fmt.Errorf("%s has changed since the selection; not replaced", old.Path)
	}
	to := env.replacedPath(old.Path)
	if err := env.Journal.Move(ctx, "destination", env.DstFS, old.Path, to); err != nil {
		return err
	}
	if err := env.writeRecord(ctx, "destination", env.DstFS, to, record{Kept: it.Oshash, Path: it.Dst}); err != nil {
		return errors.Join(err, env.swapBack(ctx, it))
	}
	return nil
}

// replacedPath is where a replaced destination file goes today.
func (env *Env) replacedPath(p string) string {
	if env.today == "" {
		env.today = time.Now().Format(DayLayout)
	}
	return QuarantinePath(env.DstQuarantine, env.today, p)
}

// swapBack returns the old file when the new one could not take its place.
func (env *Env) swapBack(ctx context.Context, it *Item) error {
	old := it.Replaces.Destination.Path
	q := env.replacedPath(old)
	if err := env.Journal.Move(ctx, "destination", env.DstFS, q, old); err != nil {
		return err
	}
	if err := env.DstFS.Remove(ctx, q+recordSuffix); err != nil && !errors.Is(err, files.ErrNotExist) {
		return err
	}
	return nil
}

// inherit hands the replaced file's subtitles to the new one, where the new
// one has none of that name; the others join their old video.
func (env *Env) inherit(ctx context.Context, it *Item) {
	old := it.Replaces.Destination.Path
	entries, err := env.DstFS.ReadDir(ctx, path.Dir(old))
	if err != nil {
		if !errors.Is(err, files.ErrNotExist) {
			env.logf("subtitles of %s not looked for: %v", old, err)
		}
		return
	}
	for _, suffix := range files.Sidecars(entries, old) {
		from, to := files.WithSuffix(old, suffix), files.WithSuffix(it.Dst, suffix)
		err := env.Journal.Move(ctx, "destination", env.DstFS, from, to)
		if errors.Is(err, files.ErrExist) {
			err = env.Journal.Move(ctx, "destination", env.DstFS, from, files.WithSuffix(env.replacedPath(old), suffix))
		}
		if err != nil {
			env.logf("subtitles: %s not moved: %v", from, err)
		}
	}
	root := strings.TrimSuffix(env.Rules.DestRoot, "/") + "/"
	for d := path.Dir(old); strings.HasPrefix(d, root); d = path.Dir(d) {
		if env.DstFS.Remove(ctx, d) != nil {
			break
		}
	}
}

// Adopt gives each file that replaced another the replaced file's scene, so
// what was curated on it stays: the scene the scan made is merged into it.
// It returns the scenes' ids.
func Adopt(ctx context.Context, env *Env, placed []*Item) ([]string, error) {
	var ids []string
	var errs []error
	for _, it := range placed {
		if it.Replaces == nil {
			continue
		}
		found, err := env.Dst.ScenesByOshash(ctx, []string{it.Oshash})
		if err != nil {
			return ids, errors.Join(append(errs, err)...)
		}
		into := it.Replaces.DestinationScene
		sc, f, ok := fileOf(found, it.Oshash)
		if !ok {
			errs = append(errs, fmt.Errorf("the destination lists no file for %s, so its scene %s still has the old one", it.Dst, into))
			continue
		}
		if err := env.Dst.AbsorbScene(ctx, into, sc.ID, f.ID); err != nil {
			errs = append(errs, fmt.Errorf("%s replaced a file of scene %s but is still its own scene %s; merge them by hand: %w", it.Dst, into, sc.ID, err))
			ids = append(ids, sc.ID)
			continue
		}
		ids = append(ids, into)
		if ph := it.Replaces.phash; ph != "" && f.Phash != ph {
			// A merge may give the file another id.
			if found, err = env.Dst.ScenesByOshash(ctx, []string{it.Oshash}); err == nil {
				if _, f, ok = fileOf(found, it.Oshash); ok {
					err = env.Dst.SetPhash(ctx, f.ID, ph)
				}
			}
			if err != nil {
				env.logf("phash of %s not set: %v", it.Dst, err)
			}
		}
	}
	return ids, errors.Join(errs...)
}

func fileOf(scenes map[string]server.Scene, oshash string) (server.Scene, server.File, bool) {
	sc := scenes[oshash]
	i := slices.IndexFunc(sc.Files, func(f server.File) bool { return f.Oshash == oshash })
	if i < 0 {
		return sc, server.File{}, false
	}
	return sc, sc.Files[i], true
}

// Forget has the destination server drop the records of the replaced
// files. It runs once the journal is gone: until then an undo may bring
// the old file back, and the curated scene must still know it.
func Forget(ctx context.Context, env *Env, placed []*Item) error {
	var errs []error
	for _, it := range placed {
		if it.Replaces == nil {
			continue
		}
		found, err := env.Dst.ScenesByOshash(ctx, []string{it.Oshash})
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		sc, _, ok := fileOf(found, it.Oshash)
		if !ok {
			continue
		}
		var gone []server.File
		for _, f := range sc.Files {
			if f.Oshash == it.Oshash {
				continue
			}
			if _, err := env.DstFS.Stat(ctx, env.DstPaths.ToHost(f.Path)); errors.Is(err, files.ErrNotExist) {
				gone = append(gone, f)
			}
		}
		if len(gone) == 0 {
			continue
		}
		if err := env.Dst.ForgetFiles(ctx, gone); err != nil {
			errs = append(errs, fmt.Errorf("scene %s still lists its replaced file; a clean on the destination server drops it: %w", sc.ID, err))
		}
	}
	if len(errs) == 0 {
		env.replaced = nil
	}
	return errors.Join(errs...)
}

// WithoutReplaced leaves out of scenes the files this run moved into the
// destination's quarantine, which the server still lists.
func (env *Env) WithoutReplaced(scenes []server.Scene) []server.Scene {
	if len(env.replaced) == 0 {
		return scenes
	}
	out := make([]server.Scene, 0, len(scenes))
	for _, sc := range scenes {
		var keep []server.File
		for _, f := range sc.Files {
			if !env.replaced[strings.ToLower(env.DstPaths.ToHost(f.Path))] {
				keep = append(keep, f)
			}
		}
		if len(keep) == 0 && len(sc.Files) > 0 {
			continue
		}
		sc.Files = keep
		out = append(out, sc)
	}
	return out
}

func (env *Env) inputsWithoutReplaced(inputs []plan.Input) []plan.Input {
	out := make([]plan.Input, 0, len(inputs))
	for _, in := range inputs {
		if scs := env.WithoutReplaced([]server.Scene{in.Scene}); len(scs) == 1 {
			in.Scene = scs[0]
			out = append(out, in)
		}
	}
	return out
}
