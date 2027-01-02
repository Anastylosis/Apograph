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
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/meta"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/text"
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
// does, and runs true. options are more ssh options, as KEY=VALUE.
func (t Target) LoginCommand(options ...string) []string {
	argv := []string{"ssh", "-p", fmt.Sprint(t.Port), "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
	for _, o := range options {
		argv = append(argv, "-o", o)
	}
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
	// Waiting keeps the arrivals whose metadata is still to come over. Their
	// originals stay on the source until it has.
	Waiting meta.PendingFile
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
		logLine(env.Log, format, args...)
	}
}

// Item is one file to bring over.
type Item struct {
	plan.Row
	// Root is the source host folder the file was found under, and Rel its
	// path below it; the copy keeps Rel under Staging.
	Root   string `json:"-"`
	Rel    string `json:"-"`
	Staged string `json:"-"`
	// Conflict says why the file cannot be placed; it is then not copied.
	Conflict string `json:"conflict,omitempty"`
	// InStaging means an earlier run already copied it whole.
	InStaging bool `json:"in_staging,omitempty"`
	// Sidecars are subtitle files that travel with the video.
	Sidecars []Sidecar `json:"subtitles,omitempty"`
	// Replaces is set when the file takes the place of the destination's
	// encode of its scene.
	Replaces *SameScene `json:"replaces,omitempty"`

	// moves are the file moves a replacement made, for GiveBack.
	moves [][2]string
	// aside is where the replaced file went.
	aside string
}

// Sidecar is a subtitle file named after an item's video.
type Sidecar struct {
	Rel    string `json:"-"`
	Staged string `json:"-"`
	Dst    string `json:"destination"`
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
	// Restored are files brought back from the quarantine by hand, which
	// therefore stay on the source.
	Restored []string
	// Unmatched are the entries of Exclude that no file answered to.
	Unmatched []string
	// Renamed are files the destination has under a name its server does
	// not know; they are neither brought over nor quarantined.
	Renamed []Renamed
	// Same are the files whose scene the destination has in another encode
	// and that are not brought over: undecided, or done without.
	Same []SameScene
	// Held are files the destination has only where config.ignore points:
	// neither brought over again nor quarantined.
	Held []Held
}

// Held is a source file whose only copy on the destination is held by
// another tool.
type Held struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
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
	inputs, excluded := env.notExcluded(inputs, env.Exclude, &unmatched)
	back, err := restoredHashes(ctx, env.SrcFS, env.Quarantine)
	if err != nil {
		return nil, err
	}
	inputs, restored := env.notExcluded(inputs, back, &[]string{})
	p, err := plan.Make(ctx, env.Rules, env.SrcPaths, inputs, env.Durations)
	if err != nil {
		return nil, err
	}
	sel := &Selection{Scenes: len(inputs), Excluded: excluded, Restored: restored}
	// Listings of the two disks, for this selection only.
	onSrc, onDst := files.NewListings(env.SrcFS), files.NewListings(env.DstFS)
	if p.Rows, sel.Gone, err = env.onSource(ctx, onSrc, p.Rows); err != nil {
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
	p.Rows, sel.Unmatched = env.leftAlone(p.Rows, sel, back, unmatched)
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
	if p.Rows, sel.Held, err = env.held(ctx, p.Rows, have); err != nil {
		return nil, err
	}
	renamed, gone, err := env.onDisk(ctx, onDst, have, sizes)
	if err != nil {
		return nil, err
	}
	p.Rows = slices.DeleteFunc(p.Rows, func(r plan.Row) bool {
		rn, ok := renamed[r.Oshash]
		if ok {
			rn.Source = r.Src
			sel.Renamed = append(sel.Renamed, rn)
		}
		return ok
	})

	missing := slices.DeleteFunc(slices.Clone(p.Rows), func(r plan.Row) bool { _, ok := have[r.Oshash]; return ok })
	same, err := env.sameScenes(ctx, missing, inputs)
	if err != nil {
		return nil, err
	}

	env.newTwins(missing, inputs, same)
	env.noteGone(missing, gone, same)

	taken := map[string]bool{}
	for _, r := range missing {
		taken[strings.ToLower(r.Dst)] = true
	}
	spelling := files.NewSpelling(onDst)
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
			if r.Dst, err = freeName(ctx, onDst, taken, r.Dst); err != nil {
				return nil, err
			}
			taken[strings.ToLower(r.Dst)] = true
		}
		prefix, _, _ := env.SrcPaths.Resolve(r.ServerPath)
		root := env.SrcPaths.ToHost(prefix)
		rel := strings.TrimPrefix(strings.TrimPrefix(r.Src, root), "/")
		it := Item{Row: r, Root: root, Rel: rel, Staged: path.Join(env.stagingFor(root), rel), Replaces: replaces}
		if env.Sidecars {
			if it.Sidecars, err = sidecars(ctx, onSrc, it); err != nil {
				return nil, err
			}
		}
		if it.Conflict, err = conflict(ctx, onDst, r.Dst); err != nil {
			return nil, err
		}
		if info, err := env.DstFS.Stat(ctx, it.Staged); err == nil && info.Size == r.Size {
			it.InStaging = true
		} else if err != nil && !errors.Is(err, files.ErrNotExist) {
			return nil, err
		}
		sel.Items = append(sel.Items, it)
	}
	sel.settleNew()
	return sel, nil
}

// noteGone says what becomes of the rows the destination server lists at
// paths its disk no longer has, gone by oshash.
func (env *Env) noteGone(rows []plan.Row, gone map[string]string, same map[string]*SameScene) {
	for _, r := range rows {
		listed, ok := gone[r.Oshash]
		switch {
		case !ok:
		case same[r.Src] != nil && same[r.Src].Destination.Path != "":
			env.logf("the destination server lists %s at %s, which is not on disk: replaced by another encode, or removed. %s is compared with the scene's encode that is there, %s; a clean on the destination server drops the old listing",
				r.Oshash, listed, r.Src, same[r.Src].Destination.Path)
		default:
			env.logf("the destination server lists %s at %s, which is not on disk, and no other encode of its scene is there; bringing %s over again", r.Oshash, listed, r.Src)
		}
	}
}

// held takes out of rows the files the destination lacks but for copies
// config.ignore leaves out: another tool, a duplicate finder say, holds
// those, and they may be on their way out.
func (env *Env) held(ctx context.Context, rows []plan.Row, have map[string][]string) ([]plan.Row, []Held, error) {
	var lacking []string
	for _, r := range rows {
		if _, ok := have[r.Oshash]; !ok && !slices.Contains(lacking, r.Oshash) {
			lacking = append(lacking, r.Oshash)
		}
	}
	found, err := server.Held(ctx, env.Dst, lacking)
	if err != nil || len(found) == 0 {
		return rows, nil, err
	}
	var out []Held
	rows = slices.DeleteFunc(rows, func(r plan.Row) bool {
		paths, ok := found[r.Oshash]
		if ok {
			h := Held{Source: r.Src}
			if len(paths) > 0 {
				h.Destination = env.DstPaths.ToHost(paths[0])
			}
			out = append(out, h)
		}
		return ok
	})
	return rows, out, nil
}

// onSource drops the rows whose file is not on the source's disk: the
// source server lists quarantined files until its clean task runs.
func (env *Env) onSource(ctx context.Context, disk *files.Listings, rows []plan.Row) ([]plan.Row, int, error) {
	there := make([]bool, len(rows))
	step := env.progress("looking at the source's files", len(rows))
	err := each(ctx, lookers, len(rows), func(i int) error {
		defer step()
		_, err := disk.Stat(ctx, rows[i].Src)
		if errors.Is(err, files.ErrNotExist) {
			return nil
		}
		there[i] = err == nil
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	kept := rows[:0:0]
	for i, r := range rows {
		if there[i] {
			kept = append(kept, r)
		}
	}
	if gone := len(rows) - len(kept); gone > 0 {
		env.logf("the source server lists %s no longer on its disk; a clean on the source server drops them", text.Count(gone, "file"))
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
		env.logf("left out %s in a quarantine folder; the source server should not scan it", text.Count(dropped, "file"))
	}
	return out
}

// leftAlone drops the rows Exclude or back, the restored files, name by an
// oshash the server did not have, and returns what of unmatched is left.
func (env *Env) leftAlone(rows []plan.Row, sel *Selection, back, unmatched []string) ([]plan.Row, []string) {
	rows = slices.DeleteFunc(rows, func(r plan.Row) bool {
		switch {
		case slices.Contains(env.Exclude, r.Oshash):
			sel.Excluded = append(sel.Excluded, r.Src)
			unmatched = slices.DeleteFunc(unmatched, func(x string) bool { return x == r.Oshash })
		case slices.Contains(back, r.Oshash):
			sel.Restored = append(sel.Restored, r.Src)
		default:
			return false
		}
		return true
	})
	return rows, unmatched
}

// notExcluded drops the files exclude names from the inputs, and gives
// their host paths. What matched is taken off unmatched.
func (env *Env) notExcluded(inputs []plan.Input, exclude []string, unmatched *[]string) ([]plan.Input, []string) {
	if len(exclude) == 0 {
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
			if slices.ContainsFunc(exclude, names) {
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
// another size is another file, put there since the server looked. One found
// under another name in the same folder was renamed behind the server's
// back: those are returned, by oshash.
func (env *Env) onDisk(ctx context.Context, disk *files.Listings, have map[string][]string, sizes map[string]int64) (renamed map[string]Renamed, gone map[string]string, err error) {
	hashes := slices.Sorted(maps.Keys(have))
	missing := make([]bool, len(hashes))
	moved := make([]*Renamed, len(hashes))
	step := env.progress("looking at the destination's files", len(hashes))
	err = each(ctx, lookers, len(hashes), func(i int) error {
		defer step()
		h := hashes[i]
		if len(have[h]) == 0 {
			return nil
		}
		for _, p := range have[h] {
			host := env.DstPaths.ToHost(p)
			if env.inPassing(host) {
				continue
			}
			info, err := disk.Stat(ctx, host)
			if err == nil && (sizes[h] == 0 || info.Size == sizes[h]) {
				return nil
			}
			if err != nil && !errors.Is(err, files.ErrNotExist) {
				return err
			}
		}
		missing[i] = true
		for _, p := range have[h] {
			host := env.DstPaths.ToHost(p)
			if sizes[h] == 0 || env.inPassing(host) {
				continue
			}
			var err error
			if moved[i], err = env.otherName(ctx, disk, host, h, sizes[h]); err != nil || moved[i] != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	renamed, gone = map[string]Renamed{}, map[string]string{}
	for i, h := range hashes {
		switch {
		case moved[i] != nil:
			renamed[h] = *moved[i]
		case missing[i]:
			gone[h] = env.DstPaths.ToHost(have[h][0])
		default:
			continue
		}
		delete(have, h)
	}
	return renamed, gone, nil
}

// otherName looks in the folder of host, which is not there, for a file of
// its size and oshash.
func (env *Env) otherName(ctx context.Context, disk *files.Listings, host, oshash string, size int64) (*Renamed, error) {
	entries, err := disk.Dir(ctx, path.Dir(host))
	if errors.Is(err, files.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		p := path.Join(path.Dir(host), e.Name)
		if e.IsDir || e.Size != size || p == host {
			continue
		}
		h, err := files.Oshash(ctx, env.DstFS, p)
		if err != nil {
			if fatal(ctx, err) {
				return nil, err
			}
			env.logf("%s not compared with %s: %v", p, host, err)
			continue
		}
		if h == oshash {
			return &Renamed{Listed: host, OnDisk: p}, nil
		}
	}
	return nil, nil
}

func sidecars(ctx context.Context, disk *files.Listings, it Item) ([]Sidecar, error) {
	entries, err := disk.Dir(ctx, path.Dir(it.Src))
	if err != nil {
		return nil, fmt.Errorf("looking for subtitles: %w", err)
	}
	var out []Sidecar
	for _, suffix := range files.Sidecars(entries, it.Src) {
		rel := files.WithSuffix(it.Rel, suffix)
		out = append(out, Sidecar{Rel: rel, Staged: files.WithSuffix(it.Staged, suffix), Dst: files.WithSuffix(it.Dst, suffix)})
	}
	return out, nil
}

// conflict reports a destination name already taken, whatever its case.
func conflict(ctx context.Context, disk *files.Listings, dst string) (string, error) {
	dir, name := path.Split(dst)
	entries, err := disk.Dir(ctx, dir)
	if err != nil && !errors.Is(err, files.ErrNotExist) {
		return "", err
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
			line(unescape(l))
		}
	}, argv...)
	if err != nil {
		return fmt.Errorf("rsync from %s: %w", root, err)
	}
	return nil
}

// unescape undoes what rsync does to the bytes of a name it thinks it cannot
// print: a \# and three octal digits each, every letter with an accent too.
func unescape(l string) string {
	return escaped.ReplaceAllStringFunc(l, func(e string) string {
		n, err := strconv.ParseUint(e[2:], 8, 8)
		if err != nil {
			return e
		}
		return string([]byte{byte(n)})
	})
}

var escaped = regexp.MustCompile(`\\#[0-3][0-7]{2}`)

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

// groupFiles is how many files are moved by one command on their host. A
// cut can leave this many moves for undo to look at.
const groupFiles = 50

// Place moves each copied file from staging to its planned name, and
// removes the staging folders it empties. Files that replace another go
// one by one, the others in groups.
func Place(ctx context.Context, env *Env, items []*Item) ([]*Item, error) {
	var placed, plain, replacing []*Item
	var errs []error
	for _, it := range items {
		if it.Replaces != nil {
			replacing = append(replacing, it)
		} else {
			plain = append(plain, it)
		}
	}
	disk := files.NewListings(env.DstFS)
	n := 0
	for group := range slices.Chunk(plain, groupFiles) {
		done, err := env.placeGroup(ctx, disk, group)
		placed = append(placed, done...)
		if err != nil {
			errs = append(errs, err)
			if stops(ctx, err) {
				return placed, errors.Join(errs...)
			}
		}
		n += len(group)
		env.logf("place: %d/%d", n, len(items))
	}
	for _, it := range replacing {
		if err := env.replace(ctx, it); err != nil {
			errs = append(errs, err)
			continue
		}
		placed = append(placed, it)
	}
	return placed, errors.Join(errs...)
}

// stops says whether an error ends a loop over groups of moves.
func stops(ctx context.Context, err error) bool {
	return fatal(ctx, err) || errors.Is(err, files.ErrHalfDone)
}

// placeGroup places items and then the subtitles of those that made it.
func (env *Env) placeGroup(ctx context.Context, disk *files.Listings, items []*Item) ([]*Item, error) {
	acts := make([]files.Act, len(items))
	for i, it := range items {
		acts[i] = files.Act{Op: files.ActMove, From: it.Staged, To: it.Dst}
	}
	var placed []*Item
	var errs []error
	var staged []string
	for i, err := range env.Journal.Group(ctx, "destination", env.DstFS, disk, acts) {
		if err != nil {
			errs = append(errs, err)
			continue
		}
		placed = append(placed, items[i])
		staged = append(staged, items[i].Staged)
	}
	if err := errors.Join(errs...); err != nil && stops(ctx, err) {
		return placed, err
	}
	return placed, errors.Join(append(errs, env.placeSidecars(ctx, disk, placed), env.pruneAbove(ctx, "destination", env.DstFS, disk, staged, env.Staging))...)
}

// replace places a file that takes the place of the destination's.
func (env *Env) replace(ctx context.Context, it *Item) error {
	if err := env.swapOut(ctx, it); err != nil {
		return fmt.Errorf("replacing %s: %w", it.Replaces.Destination.Path, err)
	}
	if err := env.Journal.Move(ctx, "destination", env.DstFS, it.Staged, it.Dst); err != nil {
		if !fatal(ctx, err) && !errors.Is(err, files.ErrHalfDone) {
			err = errors.Join(err, env.GiveBack(ctx, it))
		}
		return err
	}
	it.moved(it.Staged, it.Dst)
	disk := files.NewListings(env.DstFS)
	err := env.placeSidecars(ctx, disk, []*Item{it})
	env.inherit(ctx, it)
	if env.replaced == nil {
		env.replaced = map[string]bool{}
	}
	env.replaced[strings.ToLower(it.Replaces.Destination.Path)] = true
	if perr := env.pruneAbove(ctx, "destination", env.DstFS, disk, []string{it.Staged}, env.Staging); perr != nil {
		err = errors.Join(err, perr)
	}
	if err != nil {
		// The replacement itself stands, and a lost host shows again soon.
		env.logf("%s: %v", it.Dst, err)
	}
	return nil
}

// placeSidecars moves the items' subtitles that made it into staging next
// to the placed videos. One whose name is taken is dropped from staging.
// Only what stops the run is an error.
func (env *Env) placeSidecars(ctx context.Context, disk *files.Listings, items []*Item) error {
	var acts []files.Act
	var of []*Item
	for _, it := range items {
		for _, sc := range it.Sidecars {
			acts, of = append(acts, files.Act{Op: files.ActMove, From: sc.Staged, To: sc.Dst}), append(of, it)
		}
	}
	var errs []error
	for i, err := range env.Journal.Group(ctx, "destination", env.DstFS, disk, acts) {
		switch a := acts[i]; {
		case err == nil:
			of[i].moved(a.From, a.To)
		case stops(ctx, err):
			errs = append(errs, err)
		case !errors.Is(err, files.ErrNotExist):
			env.logf("subtitles: %s not placed: %v", a.To, err)
			_ = env.DstFS.Remove(ctx, a.From)
		}
	}
	return errors.Join(errs...)
}

// pruneAbove removes the folders above paths that are now empty, up to top,
// which stays. Only what stops the run is an error.
func (env *Env) pruneAbove(ctx context.Context, side string, fs files.FS, disk *files.Listings, paths []string, top string) error {
	above := strings.TrimSuffix(path.Clean(top), "/") + "/"
	seen := map[string]bool{}
	var dirs []string
	for _, p := range paths {
		for d := path.Dir(p); strings.HasPrefix(d, above) && !seen[d]; d = path.Dir(d) {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	slices.SortFunc(dirs, func(a, b string) int {
		return cmp.Or(cmp.Compare(strings.Count(b, "/"), strings.Count(a, "/")), strings.Compare(a, b))
	})
	acts := make([]files.Act, len(dirs))
	for i, d := range dirs {
		acts[i] = files.Act{Op: files.ActPrune, From: d}
	}
	for _, err := range env.Journal.Group(ctx, side, fs, disk, acts) {
		if err != nil && fatal(ctx, err) {
			return err
		}
	}
	return nil
}

// Scan has the destination scan the placed files, and
// returns the placed files it still does not know.
func Scan(ctx context.Context, env *Env, placed []*Item) ([]*Item, error) {
	if len(placed) == 0 {
		return nil, nil
	}
	var videos, hashes []string
	for _, it := range placed {
		videos = append(videos, env.DstPaths.ToServer(it.Dst))
		hashes = append(hashes, it.Oshash)
	}
	if err := env.Dst.ScanVideos(ctx, videos, server.Folders(videos)); err != nil {
		return nil, fmt.Errorf("destination scan: %w", err)
	}
	missing, err := env.unhashed(ctx, placed, hashes)
	if err != nil || len(missing) == 0 {
		return missing, err
	}
	// Cove gives small files no oshash, and everything from here on goes by
	// it. It is read from the copy itself: the verify relies on it.
	given := false
	for _, it := range missing {
		h, err := files.Oshash(ctx, env.DstFS, it.Dst)
		if err == nil && h == it.Oshash {
			err = env.Dst.SetOshash(ctx, env.DstPaths.ToServer(it.Dst), h)
			given = given || err == nil
		}
		if err != nil {
			if fatal(ctx, err) {
				return nil, err
			}
			env.logf("the oshash of %s could not be given to the destination server: %v", it.Dst, err)
		}
	}
	if !given {
		return missing, nil
	}
	return env.unhashed(ctx, placed, hashes)
}

// unhashed are the placed items whose oshash no file on the destination
// server has.
func (env *Env) unhashed(ctx context.Context, placed []*Item, hashes []string) ([]*Item, error) {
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

// moveSidecars renames the subtitles of a video that moved from src to dst,
// and reports whether any did.
func (env *Env) moveSidecars(ctx context.Context, src, dst string) bool {
	entries, err := env.DstFS.ReadDir(ctx, path.Dir(src))
	if err != nil {
		return false
	}
	moved := false
	for _, suffix := range files.Sidecars(entries, src) {
		if err := env.Journal.Move(ctx, "destination", env.DstFS, files.WithSuffix(src, suffix), files.WithSuffix(dst, suffix)); err != nil {
			env.logf("subtitles: %s not moved: %v", files.WithSuffix(src, suffix), err)
			continue
		}
		moved = true
	}
	return moved
}

// PlanReplan plans the names of the inputs' files from the destination's
// metadata, each folder spelled as it already is on the destination's disk,
// whatever its case. The rows that move are those Replan moves.
func PlanReplan(ctx context.Context, env *Env, inputs []plan.Input) ([]plan.Row, error) {
	if err := env.noteStale(ctx, inputs); err != nil {
		return nil, err
	}
	p, err := plan.Make(ctx, env.Rules, env.DstPaths, env.inputsWithoutReplaced(inputs), env.Durations)
	if err != nil {
		return nil, err
	}
	spelling := files.NewSpelling(files.NewListings(env.DstFS))
	step := env.progress("looking at the destination's folders", len(p.Rows))
	for i := range p.Rows {
		r := &p.Rows[i]
		if r.Dst, err = spelling.Resolve(ctx, env.Rules.DestRoot, r.Dst); err != nil {
			return nil, err
		}
		if r.Moves() && env.replaced[strings.ToLower(r.Dst)] {
			r.Dst = r.Src
		}
		step()
	}
	return p.Rows, nil
}

// Replan names the destination's files from the destination's own
// metadata, now that it has some, and moves those whose name changed. The
// destination then scans the folders they left and went to.
func Replan(ctx context.Context, env *Env, inputs []plan.Input) ([]plan.Row, error) {
	rows, err := PlanReplan(ctx, env, inputs)
	if err != nil {
		return nil, err
	}
	return Rename(ctx, env, rows)
}

// Subtitles are the subtitle files on the destination that go with the
// video at p.
func Subtitles(ctx context.Context, disk *files.Listings, p string) ([]string, error) {
	entries, err := disk.Dir(ctx, path.Dir(p))
	if err != nil && !errors.Is(err, files.ErrNotExist) {
		return nil, err
	}
	var out []string
	for _, suffix := range files.Sidecars(entries, p) {
		out = append(out, files.WithSuffix(p, suffix))
	}
	return out, nil
}

// Rename moves the rows of PlanReplan whose name changed, with their
// subtitles, and has the destination scan the folders they left and went to.
func Rename(ctx context.Context, env *Env, rows []plan.Row) ([]plan.Row, error) {
	var moved []plan.Row
	var errs []error
	seen := map[string]bool{}
	var dirs, videos, withSubs []string
	addDir := func(hostDir string) {
		d := env.DstPaths.ToServer(hostDir)
		if !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	for _, r := range rows {
		if !r.Moves() {
			continue
		}
		if err := env.Journal.Move(ctx, "destination", env.DstFS, r.Src, r.Dst); err != nil {
			errs = append(errs, err)
			continue
		}
		moved = append(moved, r)
		video := env.DstPaths.ToServer(r.Dst)
		videos = append(videos, video)
		if env.moveSidecars(ctx, r.Src, r.Dst) {
			withSubs = append(withSubs, video)
		}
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
		if err := env.Dst.ScanVideos(ctx, videos, dirs); err != nil {
			errs = append(errs, fmt.Errorf("destination scan: %w", err))
		} else if len(withSubs) > 0 {
			if err := env.Dst.AttachSubtitles(ctx, withSubs); err != nil {
				errs = append(errs, fmt.Errorf("destination scan for subtitles: %w", err))
			}
		}
	}
	return moved, errors.Join(errs...)
}
