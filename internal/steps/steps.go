// Package steps carries a selection from the source library into the
// curated one: select what the destination lacks, copy it into staging,
// place it under its planned name, and have the destination scan it.
// Every file operation goes through the run's journal.
package steps

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
)

// Target is how the source host reaches the destination host for copies.
type Target struct {
	User string
	Host string
	Port int
	// Key is a path on the source host; empty uses its defaults.
	Key string
}

func (t Target) login() string {
	if t.User != "" {
		return t.User + "@" + t.Host
	}
	return t.Host
}

// String is how the target is reached: user@host:port.
func (t Target) String() string { return fmt.Sprintf("%s:%d", t.login(), t.Port) }

// LoginCommand logs in to the target from the source host the way rsync
// does, and runs true.
func (t Target) LoginCommand() []string {
	argv := []string{"ssh", "-p", fmt.Sprint(t.Port), "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
	if t.Key != "" {
		argv = append(argv, "-i", t.Key)
	}
	return append(argv, t.login(), "true")
}

// Env is everything the steps work with.
type Env struct {
	Rules     plan.Rules
	Durations plan.Durations
	Src, Dst  server.Server
	SrcFS     files.Streamer
	DstFS     files.FS
	SrcPaths  *pathmap.Map
	DstPaths  *pathmap.Map
	// Staging is the destination host folder copies land in; it must be on
	// the same filesystem as Rules.DestRoot.
	Staging string
	Streams int
	// BWLimit is the most all streams together copy, in bytes per second;
	// 0 for no limit.
	BWLimit int64
	// Gentle computes checksums one file at a time at low priority.
	Gentle bool
	Target Target
	// Sidecars carries subtitle files along with their videos.
	Sidecars bool
	// Quarantine is the source host folder quarantined files go to; files
	// under it are never selected.
	Quarantine string
	// DstQuarantine is the destination host folder replaced files go to;
	// empty means none is replaced.
	DstQuarantine string
	// Exclude are source files to leave alone, each an oshash, or a path on
	// the source's host or server.
	Exclude []string
	// Same decides about scenes the destination has in another encode.
	Same SameRules
	// SameHost means both sides are one host, where a path names the same
	// file on either.
	SameHost bool
	// Journal is nil on a dry run, which changes nothing.
	Journal *journal.Journal
	Log     io.Writer

	// side is "destination" for the view DestinationQuarantine gives.
	side string
	// today is the day folder replaced files go to in this run.
	today string
	// replaced are the host paths, in lower case, whose files this run moved
	// into DstQuarantine. The server lists them until Forget, and until then
	// no file may take such a name: a server that finds another file at a
	// path it knows starts a new scene there, and the curated one is lost.
	replaced map[string]bool
}

// Logf writes a progress line to Log.
func (env *Env) Logf(format string, args ...any) { env.logf(format, args...) }

func (env *Env) logf(format string, args ...any) {
	if env.Log != nil {
		fmt.Fprintf(env.Log, format+"\n", args...)
	}
}

// Item is one file to bring over.
type Item struct {
	plan.Row
	// Root is the source host folder the file was found under, and Rel its
	// path below it; the copy keeps Rel under Staging.
	Root   string
	Rel    string
	Staged string
	// Conflict says why the file cannot be placed; it is then not copied.
	Conflict string
	// InStaging means an earlier run already copied it whole.
	InStaging bool
	// Sidecars are subtitle files that travel with the video.
	Sidecars []Sidecar `json:",omitempty"`
	// Replaces is set when the file takes the place of the destination's
	// encode of its scene.
	Replaces *SameScene `json:",omitempty"`

	// moves are the file moves a replacement made, for GiveBack.
	moves [][2]string
	// aside is where the replaced file went.
	aside string
}

// Sidecar is a subtitle file named after an item's video.
type Sidecar struct {
	Rel    string
	Staged string
	Dst    string
}

// Selection is what a run would do.
type Selection struct {
	Scenes int
	Items  []Item
	// Present are files the destination already has, by oshash.
	Present []plan.Row
	// Gone counts files the source server lists that are no longer on the
	// source's disk: quarantined, or removed by hand.
	Gone int
	// Excluded are the files Exclude left out.
	Excluded []string
	// Unmatched are the entries of Exclude that no file answered to.
	Unmatched []string
	// Same are the files whose scene the destination has in another encode
	// and that are not brought over: undecided, or done without.
	Same []SameScene
}

// Bytes is the size of what still has to be copied.
func (s *Selection) Bytes() int64 {
	var n int64
	for _, it := range s.Items {
		if it.Conflict == "" && !it.InStaging {
			n += it.Size
		}
	}
	return n
}

// Select plans the inputs and keeps the files the destination lacks.
func Select(ctx context.Context, env *Env, inputs []plan.Input) (*Selection, error) {
	inputs = env.notQuarantined(inputs)
	// Left out before the names are planned, so a file that stays behind
	// does not make another one "(2)".
	unmatched := slices.Clone(env.Exclude)
	inputs, excluded := env.notExcluded(inputs, &unmatched)
	p, err := plan.Make(ctx, env.Rules, env.SrcPaths, inputs, env.Durations)
	if err != nil {
		return nil, err
	}
	sel := &Selection{Scenes: len(inputs), Excluded: excluded}
	if p.Rows, sel.Gone, err = env.onSource(ctx, p.Rows); err != nil {
		return nil, err
	}
	// A server may not have hashed a file (Cove skips small ones): the
	// copy is only skipped on an oshash, so it is computed here.
	for i := range p.Rows {
		if p.Rows[i].Oshash == "" {
			h, err := files.Oshash(ctx, env.SrcFS, p.Rows[i].Src)
			if err != nil {
				return nil, fmt.Errorf("oshash of %s: %w", p.Rows[i].Src, err)
			}
			p.Rows[i].Oshash = h
		}
	}
	p.Rows = slices.DeleteFunc(p.Rows, func(r plan.Row) bool {
		out := slices.Contains(env.Exclude, r.Oshash)
		if out {
			sel.Excluded = append(sel.Excluded, r.Src)
			unmatched = slices.DeleteFunc(unmatched, func(x string) bool { return x == r.Oshash })
		}
		return out
	})
	sel.Unmatched = unmatched
	hashes := make([]string, 0, len(p.Rows))
	sizes := map[string]int64{}
	for _, r := range p.Rows {
		sizes[r.Oshash] = r.Size
		hashes = append(hashes, r.Oshash)
	}
	have, err := env.Dst.OshashPaths(ctx, hashes)
	if err != nil {
		return nil, fmt.Errorf("destination fingerprints: %w", err)
	}
	if err := env.onDisk(ctx, have, sizes); err != nil {
		return nil, err
	}

	missing := slices.DeleteFunc(slices.Clone(p.Rows), func(r plan.Row) bool { _, ok := have[r.Oshash]; return ok })
	same, err := env.sameScenes(ctx, missing, inputs)
	if err != nil {
		return nil, err
	}

	dirs := map[string][]files.Info{}
	taken := map[string]bool{}
	for _, r := range missing {
		taken[strings.ToLower(r.Dst)] = true
	}
	srcDirs := map[string][]files.Info{}
	spelling := files.NewSpelling(env.DstFS)
	for _, r := range p.Rows {
		if _, ok := have[r.Oshash]; ok {
			sel.Present = append(sel.Present, r)
			continue
		}
		twin := same[r.Src]
		if twin != nil && twin.Decision != KeepBoth && twin.Decision != KeepSource {
			sel.Same = append(sel.Same, *twin)
			continue
		}
		if r.Dst, err = spelling.Resolve(ctx, env.Rules.DestRoot, r.Dst); err != nil {
			return nil, err
		}
		var replaces *SameScene
		if twin != nil {
			if twin.Decision == KeepSource {
				// Even when the old file has the planned name, the new one
				// gets another for now: see replaced.
				replaces = twin
			}
			if r.Dst, err = freeName(ctx, env.DstFS, dirs, taken, r.Dst); err != nil {
				return nil, err
			}
			taken[strings.ToLower(r.Dst)] = true
		}
		prefix, _, _ := env.SrcPaths.Resolve(r.ServerPath)
		root := env.SrcPaths.ToHost(prefix)
		rel := strings.TrimPrefix(strings.TrimPrefix(r.Src, root), "/")
		it := Item{Row: r, Root: root, Rel: rel, Staged: path.Join(env.stagingFor(root), rel), Replaces: replaces}
		if env.Sidecars {
			if it.Sidecars, err = sidecars(ctx, env.SrcFS, srcDirs, it); err != nil {
				return nil, err
			}
		}
		if it.Conflict, err = conflict(ctx, env.DstFS, dirs, r.Dst); err != nil {
			return nil, err
		}
		if info, err := env.DstFS.Stat(ctx, it.Staged); err == nil && info.Size == r.Size {
			it.InStaging = true
		} else if err != nil && !errors.Is(err, files.ErrNotExist) {
			return nil, err
		}
		sel.Items = append(sel.Items, it)
	}
	return sel, nil
}

// onSource drops the rows whose file is not on the source's disk: the
// source server lists quarantined files until its clean task runs.
func (env *Env) onSource(ctx context.Context, rows []plan.Row) ([]plan.Row, int, error) {
	kept := rows[:0:0]
	for _, r := range rows {
		_, err := env.SrcFS.Stat(ctx, r.Src)
		if errors.Is(err, files.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		kept = append(kept, r)
	}
	if gone := len(rows) - len(kept); gone > 0 {
		env.logf("the source server lists %d files no longer on its disk; a clean on the source server drops them", gone)
		return kept, gone, nil
	}
	return kept, 0, nil
}

// notQuarantined drops the files in the quarantine folder from the inputs,
// in case the source server scans it: they are on their way out.
func (env *Env) notQuarantined(inputs []plan.Input) []plan.Input {
	out := make([]plan.Input, 0, len(inputs))
	dropped := 0
	for _, in := range inputs {
		var keep []server.File
		for _, f := range in.Scene.Files {
			if env.asideOnSource(env.SrcPaths.ToHost(f.Path)) {
				dropped++
				continue
			}
			keep = append(keep, f)
		}
		if len(keep) == 0 && len(in.Scene.Files) > 0 {
			continue
		}
		in.Scene.Files = keep
		out = append(out, in)
	}
	if dropped > 0 {
		env.logf("left out %d files in a quarantine folder; the source server should not scan it", dropped)
	}
	return out
}

// notExcluded drops the files Exclude names from the inputs, and gives
// their host paths. What matched is taken off unmatched.
func (env *Env) notExcluded(inputs []plan.Input, unmatched *[]string) ([]plan.Input, []string) {
	if len(env.Exclude) == 0 {
		return inputs, nil
	}
	var dropped []string
	out := make([]plan.Input, 0, len(inputs))
	for _, in := range inputs {
		var keep []server.File
		for _, f := range in.Scene.Files {
			host := env.SrcPaths.ToHost(f.Path)
			names := func(x string) bool {
				return x == f.Path || x == host || (f.Oshash != "" && x == f.Oshash)
			}
			if slices.ContainsFunc(env.Exclude, names) {
				*unmatched = slices.DeleteFunc(*unmatched, names)
				dropped = append(dropped, host)
				continue
			}
			keep = append(keep, f)
		}
		if len(keep) == 0 && len(in.Scene.Files) > 0 {
			continue
		}
		in.Scene.Files = keep
		out = append(out, in)
	}
	return out, dropped
}

// onDisk drops from have the oshashes whose files the destination server
// lists but its host no longer has: after an undo, or a file removed by
// hand, the server still remembers them until its clean task runs. A file of
// another size is another file, put there since the server looked.
func (env *Env) onDisk(ctx context.Context, have map[string][]string, sizes map[string]int64) error {
	for h, paths := range have {
		if len(paths) == 0 {
			continue
		}
		found := false
		for _, p := range paths {
			if env.inPassing(env.DstPaths.ToHost(p)) {
				continue
			}
			info, err := env.DstFS.Stat(ctx, env.DstPaths.ToHost(p))
			if err == nil {
				if sizes[h] != 0 && info.Size != sizes[h] {
					continue
				}
				found = true
				break
			}
			if !errors.Is(err, files.ErrNotExist) {
				return err
			}
		}
		if !found {
			env.logf("the destination lists %s but it is not on disk; bringing it over again", h)
			delete(have, h)
		}
	}
	return nil
}

func sidecars(ctx context.Context, fs files.FS, dirs map[string][]files.Info, it Item) ([]Sidecar, error) {
	dir := path.Dir(it.Src)
	entries, ok := dirs[dir]
	if !ok {
		var err error
		if entries, err = fs.ReadDir(ctx, dir); err != nil {
			return nil, fmt.Errorf("looking for subtitles: %w", err)
		}
		dirs[dir] = entries
	}
	var out []Sidecar
	for _, suffix := range files.Sidecars(entries, it.Src) {
		rel := files.WithSuffix(it.Rel, suffix)
		out = append(out, Sidecar{Rel: rel, Staged: files.WithSuffix(it.Staged, suffix), Dst: files.WithSuffix(it.Dst, suffix)})
	}
	return out, nil
}

// conflict reports a destination name already taken, whatever its case.
func conflict(ctx context.Context, fs files.FS, dirs map[string][]files.Info, dst string) (string, error) {
	dir, name := path.Split(dst)
	entries, ok := dirs[dir]
	if !ok {
		var err error
		entries, err = fs.ReadDir(ctx, path.Clean(dir))
		if err != nil && !errors.Is(err, files.ErrNotExist) {
			return "", err
		}
		dirs[dir] = entries
	}
	for _, e := range entries {
		if strings.EqualFold(e.Name, name) {
			return "a file is already at " + path.Join(dir, e.Name), nil
		}
	}
	return "", nil
}

// streamsOf splits items into n lists of about equal size, biggest first.
func streamsOf(items []*Item, n int) [][]*Item {
	sorted := slices.Clone(items)
	slices.SortStableFunc(sorted, func(a, b *Item) int { return cmp.Compare(b.Size, a.Size) })
	out := make([][]*Item, n)
	sizes := make([]int64, n)
	for _, it := range sorted {
		i := slices.Index(sizes, slices.Min(sizes))
		out[i] = append(out[i], it)
		sizes[i] += it.Size
	}
	return slices.DeleteFunc(out, func(s []*Item) bool { return len(s) == 0 })
}

// Copy pushes the selected files from the source host into staging with
// rsync, in parallel streams. It returns the items now whole in staging.
func Copy(ctx context.Context, env *Env, sel *Selection) ([]*Item, error) {
	var ready, todo []*Item
	for i := range sel.Items {
		it := &sel.Items[i]
		switch {
		case it.Conflict != "":
		case it.InStaging:
			ready = append(ready, it)
		default:
			todo = append(todo, it)
		}
	}
	if len(todo) == 0 {
		return ready, nil
	}
	byRoot := map[string][]*Item{}
	for _, it := range todo {
		byRoot[it.Root] = append(byRoot[it.Root], it)
	}
	// rsync makes only the last folder of its target.
	for root := range byRoot {
		if err := env.DstFS.MkdirAll(ctx, env.stagingFor(root)); err != nil {
			return ready, err
		}
	}
	streams := map[string][][]*Item{}
	running := 0
	for root, items := range byRoot {
		streams[root] = streamsOf(items, env.Streams)
		running += len(streams[root])
	}
	var (
		mu     sync.Mutex
		done   int
		errs   []error
		copied []*Item
		wg     sync.WaitGroup
	)
	for root := range streams {
		for _, stream := range streams[root] {
			wg.Go(func() {
				err := env.rsync(ctx, root, stream, running, func() {
					mu.Lock()
					done++
					env.logf("copy: %d/%d", done, len(todo))
					mu.Unlock()
				})
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					errs = append(errs, err)
					return
				}
				copied = append(copied, stream...)
			})
		}
	}
	wg.Wait()
	for _, it := range copied {
		info, err := env.DstFS.Stat(ctx, it.Staged)
		switch {
		case err != nil:
			errs = append(errs, err)
		case info.Size != it.Size:
			errs = append(errs, fmt.Errorf("%s: %d bytes after the copy, %d expected", it.Staged, info.Size, it.Size))
		default:
			ready = append(ready, it)
		}
	}
	return ready, errors.Join(errs...)
}

// rsync copies items from root into staging. Copies are not journaled:
// staging is Apograph's own, a later run places what it finds whole there,
// and rsync resumes what it finds partial. running is how many streams share
// the bandwidth limit.
func (env *Env) rsync(ctx context.Context, root string, items []*Item, running int, progress func()) error {
	var list strings.Builder
	add := func(rel string) {
		// rsync reads a files-from line starting with # or ; as a comment.
		list.WriteString("./" + rel)
		list.WriteByte(0)
	}
	for _, it := range items {
		add(it.Rel)
		for _, sc := range it.Sidecars {
			add(sc.Rel)
		}
	}
	return env.push(ctx, root, env.stagingFor(root), list.String(), append(env.limit(running), "-a", "--partial"), func(line string) {
		if !strings.HasSuffix(line, "/") && !isSidecarLine(line, items) {
			progress()
		}
	})
}

// stagingFor is where copies from root land: each source root has its own
// folder in staging, so two roots never share a staged path.
func (env *Env) stagingFor(root string) string {
	return path.Join(env.Staging, strings.TrimPrefix(path.Clean(root), "/"))
}

// limit is rsync's flag for one of running streams' share of BWLimit. A
// bare number is KiB per second, which every rsync release understands.
func (env *Env) limit(running int) []string {
	if env.BWLimit <= 0 {
		return nil
	}
	return []string{fmt.Sprintf("--bwlimit=%d", max(1, env.BWLimit/1024/int64(running)))}
}

// push runs rsync on the source host to copy the NUL-separated paths in
// list, relative to root, into the destination host's dir. line gets each
// path rsync reports.
func (env *Env) push(ctx context.Context, root, dir, list string, flags []string, line func(string)) error {
	ssh := fmt.Sprintf("ssh -p %d -o BatchMode=yes", env.Target.Port)
	if env.Target.Key != "" {
		ssh += " -i " + shellQuote(env.Target.Key)
	}
	dest := env.Target.login() + ":" + strings.TrimSuffix(dir, "/") + "/"
	argv := append([]string{"rsync"}, flags...)
	argv = append(argv, "-s", "--from0", "--files-from=-", "--out-format=%n", "-e", ssh, strings.TrimSuffix(root, "/")+"/", dest)
	err := env.SrcFS.Stream(ctx, strings.NewReader(list), func(l string) {
		if l != "" {
			line(l)
		}
	}, argv...)
	if err != nil {
		return fmt.Errorf("rsync from %s: %w", root, err)
	}
	return nil
}

func isSidecarLine(line string, items []*Item) bool {
	for _, it := range items {
		for _, sc := range it.Sidecars {
			if sc.Rel == line {
				return true
			}
		}
	}
	return false
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Place moves each copied file from staging to its planned name, and
// removes the staging folders it empties.
func Place(ctx context.Context, env *Env, items []*Item) ([]*Item, error) {
	var placed []*Item
	var errs []error
	for _, it := range items {
		if it.Replaces != nil {
			if err := env.swapOut(ctx, it); err != nil {
				errs = append(errs, fmt.Errorf("replacing %s: %w", it.Replaces.Destination.Path, err))
				continue
			}
		}
		if err := env.Journal.Move(ctx, "destination", env.DstFS, it.Staged, it.Dst); err != nil {
			if it.Replaces != nil && !fatal(ctx, err) && !errors.Is(err, files.ErrHalfDone) {
				err = errors.Join(err, env.GiveBack(ctx, it))
			}
			errs = append(errs, err)
			continue
		}
		placed = append(placed, it)
		it.moved(it.Staged, it.Dst)
		env.placeSidecars(ctx, it)
		if it.Replaces != nil {
			env.inherit(ctx, it)
			if env.replaced == nil {
				env.replaced = map[string]bool{}
			}
			env.replaced[strings.ToLower(it.Replaces.Destination.Path)] = true
		}
		for d := path.Dir(it.Staged); strings.HasPrefix(d, strings.TrimSuffix(env.Staging, "/")+"/"); d = path.Dir(d) {
			if env.DstFS.Remove(ctx, d) != nil {
				break
			}
		}
	}
	return placed, errors.Join(errs...)
}

// placeSidecars moves the item's subtitles that made it into staging next
// to the placed video. One whose name is taken is dropped from staging.
func (env *Env) placeSidecars(ctx context.Context, it *Item) {
	for _, sc := range it.Sidecars {
		if _, err := env.DstFS.Stat(ctx, sc.Staged); err != nil {
			continue
		}
		if err := env.Journal.Move(ctx, "destination", env.DstFS, sc.Staged, sc.Dst); err != nil {
			env.logf("subtitles: %s not placed: %v", sc.Dst, err)
			_ = env.DstFS.Remove(ctx, sc.Staged)
			continue
		}
		it.moved(sc.Staged, sc.Dst)
	}
}

// Scan has the destination scan the folders files were placed in, and
// returns the placed files it still does not know.
func Scan(ctx context.Context, env *Env, placed []*Item) ([]*Item, error) {
	if len(placed) == 0 {
		return nil, nil
	}
	seen := map[string]bool{}
	var dirs, hashes []string
	for _, it := range placed {
		d := env.DstPaths.ToServer(path.Dir(it.Dst))
		if !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
		hashes = append(hashes, it.Oshash)
	}
	slices.Sort(dirs)
	if err := env.Dst.Scan(ctx, dirs); err != nil {
		return nil, fmt.Errorf("destination scan: %w", err)
	}
	have, err := env.Dst.OshashPaths(ctx, hashes)
	if err != nil {
		return nil, err
	}
	var missing []*Item
	for _, it := range placed {
		if _, ok := have[it.Oshash]; !ok {
			missing = append(missing, it)
		}
	}
	return missing, nil
}

// moveSidecars renames the subtitles of a video that moved from src to dst.
func (env *Env) moveSidecars(ctx context.Context, src, dst string) {
	entries, err := env.DstFS.ReadDir(ctx, path.Dir(src))
	if err != nil {
		return
	}
	for _, suffix := range files.Sidecars(entries, src) {
		if err := env.Journal.Move(ctx, "destination", env.DstFS, files.WithSuffix(src, suffix), files.WithSuffix(dst, suffix)); err != nil {
			env.logf("subtitles: %s not moved: %v", files.WithSuffix(src, suffix), err)
		}
	}
}

// Replan names the destination's files from the destination's own
// metadata, now that it has some, and moves those whose name changed. The
// destination then scans the folders they left and went to.
func Replan(ctx context.Context, env *Env, inputs []plan.Input) ([]plan.Row, error) {
	if err := env.noteStale(ctx, inputs); err != nil {
		return nil, err
	}
	p, err := plan.Make(ctx, env.Rules, env.DstPaths, env.inputsWithoutReplaced(inputs), env.Durations)
	if err != nil {
		return nil, err
	}
	var moved []plan.Row
	var errs []error
	seen := map[string]bool{}
	var dirs []string
	addDir := func(hostDir string) {
		d := env.DstPaths.ToServer(hostDir)
		if !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	spelling := files.NewSpelling(env.DstFS)
	for _, r := range p.Rows {
		if r.Dst, err = spelling.Resolve(ctx, env.Rules.DestRoot, r.Dst); err != nil {
			errs = append(errs, err)
			continue
		}
		if !r.Moves() || env.replaced[strings.ToLower(r.Dst)] {
			continue
		}
		err := env.Journal.Move(ctx, "destination", env.DstFS, r.Src, r.Dst)
		spelling.Forget(r.Dst)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		moved = append(moved, r)
		env.moveSidecars(ctx, r.Src, r.Dst)
		addDir(path.Dir(r.Src))
		addDir(path.Dir(r.Dst))
		root := strings.TrimSuffix(env.Rules.DestRoot, "/") + "/"
		for d := path.Dir(r.Src); strings.HasPrefix(d, root); d = path.Dir(d) {
			if env.DstFS.Remove(ctx, d) != nil {
				break
			}
		}
	}
	if len(dirs) > 0 {
		// A folder the moves emptied is gone; its parent is scanned instead,
		// up to the library itself.
		top := env.DstPaths.ToServer(path.Clean(env.Rules.DestRoot))
		for i, d := range dirs {
			for d != top && strings.HasPrefix(d, top+"/") {
				_, err := env.DstFS.Stat(ctx, env.DstPaths.ToHost(d))
				if err == nil {
					break
				}
				if !errors.Is(err, files.ErrNotExist) {
					errs = append(errs, err)
					break
				}
				d = path.Dir(d)
			}
			dirs[i] = d
		}
		slices.Sort(dirs)
		dirs = slices.Compact(dirs)
		if err := env.Dst.Scan(ctx, dirs); err != nil {
			errs = append(errs, fmt.Errorf("destination scan: %w", err))
		}
	}
	return moved, errors.Join(errs...)
}
