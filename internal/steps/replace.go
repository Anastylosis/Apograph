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
	// Scene and StashID are the curated scene a replaced file was taken
	// from; a file quarantined on the source has none.
	Scene   string `json:"scene,omitempty"`
	StashID string `json:"stash_id,omitempty"`
	// Replaced is the oshash of the destination file a better encode
	// replaced, the file the record sits beside.
	Replaced string `json:"replaced_oshash,omitempty"`
}

const recordSuffix = ".apograph-kept.json"

// IsRecord says whether a quarantined path is such a record.
func IsRecord(p string) bool { return isRecord(p) }

func isRecord(p string) bool { return strings.HasSuffix(p, recordSuffix) }

func recordAct(quarantined string, r record) (files.Act, error) {
	b, err := json.Marshal(r)
	return files.Act{Op: files.ActWrite, To: quarantined + recordSuffix, Data: append(b, '\n')}, err
}

func (env *Env) writeRecord(ctx context.Context, side string, fs files.FS, quarantined string, r record) error {
	a, err := recordAct(quarantined, r)
	if err != nil {
		return err
	}
	return env.Journal.Write(ctx, side, fs, a.To, a.Data)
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

// Side is the files of "source" or "destination".
func (env *Env) Side(side string) files.FS {
	if side == "source" {
		return env.SrcFS
	}
	return env.DstFS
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
	var srcNice, dstNice []string
	if env.Gentle {
		srcNice, dstNice = lowPriority(ctx, env.SrcFS), lowPriority(ctx, dst)
	}
	ours, err := sha256(ctx, env.SrcFS, srcNice, it.Src)
	if err != nil {
		return err
	}
	theirs, err := sha256(ctx, dst, dstNice, it.Staged)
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
	if env.today == "" {
		env.today = time.Now().Format(DayLayout)
	}
	to, err := freeAside(ctx, files.NewListings(env.DstFS), env.DstQuarantine, env.today, old.Path)
	if err != nil {
		return err
	}
	if err := env.Journal.Move(ctx, "destination", env.DstFS, old.Path, to); err != nil {
		return err
	}
	it.moved(old.Path, to)
	it.aside = to
	r := record{Kept: it.Oshash, Path: it.Dst, Scene: it.Replaces.DestinationScene, StashID: it.Replaces.StashID, Replaced: old.Oshash}
	if err := env.writeRecord(ctx, "destination", env.DstFS, to, r); err != nil {
		return errors.Join(err, env.GiveBack(ctx, it))
	}
	return nil
}

// ErrUndoNeeded means a replacement could be neither finished nor taken
// back: the run's journal must stay, for undo to reverse it.
var ErrUndoNeeded = errors.New("a replacement is half done")

// moved notes a move made for a replacing item, for GiveBack.
func (it *Item) moved(from, to string) { it.moves = append(it.moves, [2]string{from, to}) }

// GiveBack takes a replacement back, newest move first: the new file goes
// back to staging, and the old one to its place with its subtitles.
func (env *Env) GiveBack(ctx context.Context, it *Item) error {
	for i := len(it.moves) - 1; i >= 0; i-- {
		from, to := it.moves[i][0], it.moves[i][1]
		if err := env.Journal.Move(ctx, "destination", env.DstFS, to, from); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrUndoNeeded, it.Replaces.Destination.Path, err)
		}
		if err := env.DstFS.Remove(ctx, to+recordSuffix); err != nil && !errors.Is(err, files.ErrNotExist) {
			env.logf("%s stays: %v", to+recordSuffix, err)
		}
	}
	it.moves = nil
	delete(env.replaced, strings.ToLower(it.Replaces.Destination.Path))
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
		if from == to {
			continue
		}
		err := env.Journal.Move(ctx, "destination", env.DstFS, from, to)
		if errors.Is(err, files.ErrExist) {
			to = files.WithSuffix(it.aside, suffix)
			err = env.Journal.Move(ctx, "destination", env.DstFS, from, to)
		}
		if err != nil {
			env.logf("subtitles: %s not moved: %v", from, err)
			continue
		}
		it.moved(from, to)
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
// A replacement whose scene cannot be had is taken back. It returns the
// items that stand, and the scenes the replacing ones are on.
func Adopt(ctx context.Context, env *Env, placed []*Item) (stand []*Item, scenes []string, err error) {
	var errs []error
	for _, it := range placed {
		if it.Replaces == nil {
			stand = append(stand, it)
			continue
		}
		err := env.adopt(ctx, it)
		if err == nil {
			stand = append(stand, it)
			scenes = append(scenes, it.Replaces.DestinationScene)
			continue
		}
		errs = append(errs, fmt.Errorf("%s is not replaced: %w", it.Replaces.Destination.Path, err))
		// After a cut or a lost host the journal stays, and undo does this.
		if !fatal(ctx, err) {
			errs = append(errs, env.GiveBack(ctx, it))
		}
	}
	return stand, scenes, errors.Join(errs...)
}

func (env *Env) adopt(ctx context.Context, it *Item) error {
	found, err := env.Dst.ScenesByOshash(ctx, []string{it.Oshash})
	if err != nil {
		return err
	}
	into := it.Replaces.DestinationScene
	sc, f, ok := fileOf(found, it.Oshash)
	if !ok {
		return errors.New("the destination server did not pick the new file up")
	}
	// Only a scene the scan made for this file may be dissolved.
	if sc.ID != into && (len(sc.Files) > 1 || hasMetadata(sc)) {
		return fmt.Errorf("the destination already has the new file on scene %s, which has other files or metadata; merge it with scene %s by hand", sc.ID, into)
	}
	if err := env.Dst.AbsorbScene(ctx, into, sc.ID, f.ID); err != nil {
		return err
	}
	// The merge may give the file another id.
	if found, err = env.Dst.ScenesByOshash(ctx, []string{it.Oshash}); err != nil {
		return err
	}
	if sc, f, ok = fileOf(found, it.Oshash); !ok || sc.ID != into {
		return fmt.Errorf("the destination server did not move the new file to scene %s", into)
	}
	if ph := it.Replaces.phash; ph != "" && f.Phash != ph {
		if err := env.Dst.SetPhash(ctx, f.ID, ph); err != nil {
			env.logf("phash of %s not set: %v", it.Dst, err)
		}
	}
	return nil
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
// files, which frees their names. It runs once the run's journal is gone:
// until then an undo may bring the old file back, and the curated scene
// must still know it.
func Forget(ctx context.Context, env *Env, placed []*Item) error {
	var errs []error
	for _, it := range placed {
		if it.Replaces == nil {
			continue
		}
		if err := env.forget(ctx, it); err != nil {
			errs = append(errs, fmt.Errorf("the destination server still lists the replaced file %s; a clean there drops it, and `apograph replan` then settles the new file's name: %w",
				it.Replaces.Destination.Path, err))
			continue
		}
		delete(env.replaced, strings.ToLower(it.Replaces.Destination.Path))
	}
	return errors.Join(errs...)
}

func (env *Env) forget(ctx context.Context, it *Item) error {
	listed := func() ([]server.File, error) {
		found, err := env.Dst.ScenesByOshash(ctx, []string{it.Oshash})
		if err != nil {
			return nil, err
		}
		var old []server.File
		for _, f := range found[it.Oshash].Files {
			if env.DstPaths.ToHost(f.Path) == it.Replaces.Destination.Path {
				old = append(old, f)
			}
		}
		return old, nil
	}
	old, err := listed()
	if err != nil || len(old) == 0 {
		return err
	}
	if _, err := env.DstFS.Stat(ctx, it.Replaces.Destination.Path); err == nil {
		return errors.New("a file is there again")
	} else if !errors.Is(err, files.ErrNotExist) {
		return err
	}
	if err := env.Dst.ForgetFiles(ctx, old); err != nil {
		return err
	}
	if old, err = listed(); err == nil && len(old) > 0 {
		err = errors.New("the server kept the record")
	}
	return err
}

// noteStale reserves the names of files the destination lists beside
// another file of one scene but no longer has: replaced files a cut run
// never had it forget. replaced says why their names must stay free.
func (env *Env) noteStale(ctx context.Context, inputs []plan.Input) error {
	for _, in := range inputs {
		if len(in.Scene.Files) < 2 {
			continue
		}
		var gone []string
		for _, f := range in.Scene.Files {
			_, host, covered := env.DstPaths.Resolve(f.Path)
			if !covered {
				continue
			}
			_, err := env.DstFS.Stat(ctx, host)
			if errors.Is(err, files.ErrNotExist) {
				gone = append(gone, host)
			} else if err != nil {
				return err
			}
		}
		for _, host := range gone {
			if env.replaced == nil {
				env.replaced = map[string]bool{}
			}
			if k := strings.ToLower(host); !env.replaced[k] {
				env.replaced[k] = true
				env.logf("the destination server lists %s, which is gone; a clean there drops it", host)
			}
		}
	}
	return nil
}

// Reattach puts restored files back on the scenes they were replaced on,
// after the scan gave them new ones.
func Reattach(ctx context.Context, env *Env, rs []Restoring) error {
	var errs []error
	for _, r := range rs {
		if !r.restored || r.rec.Scene == "" {
			continue
		}
		if err := env.reattach(ctx, r); err != nil {
			errs = append(errs, fmt.Errorf("%s is back, but not on its scene %s: %w", r.To, r.rec.Scene, err))
		}
	}
	return errors.Join(errs...)
}

func (env *Env) reattach(ctx context.Context, r Restoring) error {
	// The id alone could be another scene's by now.
	if r.rec.StashID != "" {
		byID, err := env.Dst.ScenesByStashID(ctx, []string{r.rec.StashID})
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(byID[r.rec.StashID], func(sc server.Scene) bool { return sc.ID == r.rec.Scene }) {
			return errors.New("the scene is gone")
		}
	} else {
		// Without a stash-box id, the file that replaced this one tells.
		kept, err := env.Dst.ScenesByOshash(ctx, []string{r.rec.Kept})
		if err != nil {
			return err
		}
		if kept[r.rec.Kept].ID != r.rec.Scene {
			return errors.New("the scene no longer lists the file that replaced this one")
		}
	}
	h, err := files.Oshash(ctx, env.DstFS, r.To)
	if err != nil {
		return err
	}
	found, err := env.Dst.ScenesByOshash(ctx, []string{h})
	if err != nil {
		return err
	}
	sc, f, ok := fileOf(found, h)
	if !ok {
		return errors.New("the server did not pick the file up")
	}
	if sc.ID != r.rec.Scene && (len(sc.Files) > 1 || hasMetadata(sc)) {
		return fmt.Errorf("it is on scene %s, which has other files or metadata; merge them by hand", sc.ID)
	}
	return env.Dst.AbsorbScene(ctx, r.rec.Scene, sc.ID, f.ID)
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
