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
	Target  Target
	// Journal is nil on a dry run, which changes nothing.
	Journal *journal.Journal
	Log     io.Writer
}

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
}

// Selection is what a run would do.
type Selection struct {
	Scenes int
	Items  []Item
	// Present are files the destination already has, by oshash.
	Present []plan.Row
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
	p, err := plan.Make(ctx, env.Rules, env.SrcPaths, inputs, env.Durations)
	if err != nil {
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
	hashes := make([]string, 0, len(p.Rows))
	for _, r := range p.Rows {
		hashes = append(hashes, r.Oshash)
	}
	have, err := env.Dst.HaveOshashes(ctx, hashes)
	if err != nil {
		return nil, fmt.Errorf("destination fingerprints: %w", err)
	}

	sel := &Selection{Scenes: len(inputs)}
	dirs := map[string][]files.Info{}
	for _, r := range p.Rows {
		if have[r.Oshash] {
			sel.Present = append(sel.Present, r)
			continue
		}
		prefix, _, _ := env.SrcPaths.Resolve(r.ServerPath)
		root := env.SrcPaths.ToHost(prefix)
		rel := strings.TrimPrefix(strings.TrimPrefix(r.Src, root), "/")
		it := Item{Row: r, Root: root, Rel: rel, Staged: path.Join(env.Staging, rel)}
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
	if err := env.DstFS.MkdirAll(ctx, env.Staging); err != nil {
		return ready, err
	}
	byRoot := map[string][]*Item{}
	for _, it := range todo {
		byRoot[it.Root] = append(byRoot[it.Root], it)
	}
	var (
		mu     sync.Mutex
		done   int
		errs   []error
		copied []*Item
		wg     sync.WaitGroup
	)
	for root, items := range byRoot {
		for _, stream := range streamsOf(items, env.Streams) {
			wg.Go(func() {
				err := env.rsync(ctx, root, stream, func() {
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

func (env *Env) rsync(ctx context.Context, root string, items []*Item, progress func()) error {
	seqs := make([]int, len(items))
	var list strings.Builder
	for i, it := range items {
		seq, err := env.Journal.Begin(journal.Entry{Op: journal.OpCopy, Side: "destination", From: it.Src, To: it.Staged})
		if err != nil {
			return err
		}
		seqs[i] = seq
		list.WriteString(it.Rel)
		list.WriteByte(0)
	}
	ssh := fmt.Sprintf("ssh -p %d -o BatchMode=yes", env.Target.Port)
	if env.Target.Key != "" {
		ssh += " -i " + shellQuote(env.Target.Key)
	}
	dest := env.Target.Host + ":" + strings.TrimSuffix(env.Staging, "/") + "/"
	if env.Target.User != "" {
		dest = env.Target.User + "@" + dest
	}
	err := env.SrcFS.Stream(ctx, strings.NewReader(list.String()), func(line string) {
		if line != "" && !strings.HasSuffix(line, "/") {
			progress()
		}
	}, "rsync", "-a", "-s", "--partial", "--from0", "--files-from=-", "--out-format=%n", "-e", ssh,
		strings.TrimSuffix(root, "/")+"/", dest)
	if err != nil {
		return fmt.Errorf("rsync from %s: %w", root, err)
	}
	for _, seq := range seqs {
		if err := env.Journal.Done(seq); err != nil {
			return err
		}
	}
	return nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Place moves each copied file from staging to its planned name, and
// removes the staging folders it empties.
func Place(ctx context.Context, env *Env, items []*Item) ([]*Item, error) {
	var placed []*Item
	var errs []error
	for _, it := range items {
		if err := env.Journal.Move(ctx, "destination", env.DstFS, it.Staged, it.Dst); err != nil {
			errs = append(errs, err)
			continue
		}
		placed = append(placed, it)
		for d := path.Dir(it.Staged); strings.HasPrefix(d, strings.TrimSuffix(env.Staging, "/")+"/"); d = path.Dir(d) {
			if env.DstFS.Remove(ctx, d) != nil {
				break
			}
		}
	}
	return placed, errors.Join(errs...)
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
	have, err := env.Dst.HaveOshashes(ctx, hashes)
	if err != nil {
		return nil, err
	}
	var missing []*Item
	for _, it := range placed {
		if !have[it.Oshash] {
			missing = append(missing, it)
		}
	}
	return missing, nil
}

// Replan names the destination's files from the destination's own
// metadata, now that it has some, and moves those whose name changed. The
// destination then scans the folders they left and went to.
func Replan(ctx context.Context, env *Env, inputs []plan.Input) ([]plan.Row, error) {
	p, err := plan.Make(ctx, env.Rules, env.DstPaths, inputs, env.Durations)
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
	for _, r := range p.Rows {
		if !r.Moves() {
			continue
		}
		if err := env.Journal.Move(ctx, "destination", env.DstFS, r.Src, r.Dst); err != nil {
			errs = append(errs, err)
			continue
		}
		moved = append(moved, r)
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
		// A folder the moves emptied is gone; its parent is scanned instead.
		for i, d := range dirs {
			for {
				if _, err := env.DstFS.Stat(ctx, env.DstPaths.ToHost(d)); err == nil || d == "/" {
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
