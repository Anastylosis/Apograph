package files

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
)

// Listings answers questions about many files with a listing per folder
// instead of a round trip per file. What it has listed it does not list
// again, so it is for one phase of a run, not for a whole one. It is safe
// for concurrent use.
type Listings struct {
	fs   FS
	mu   sync.Mutex
	dirs map[string]*listing
	// there are folders known to exist.
	there map[string]bool
}

type listing struct {
	mu      sync.Mutex
	asked   int
	loaded  bool
	missing bool
	entries []Info
	byName  map[string]Info
	// dropped are names taken away before the folder was listed: the disk
	// may still show them, when the change is only planned.
	dropped map[string]bool
}

// fewStats is how many files of a folder are looked at one by one before
// the whole folder is listed: a big folder costs more than a few files.
const fewStats = 3

func NewListings(fs FS) *Listings {
	return &Listings{fs: fs, dirs: map[string]*listing{}, there: map[string]bool{}}
}

func (l *Listings) of(dir string) *listing {
	l.mu.Lock()
	defer l.mu.Unlock()
	d := l.dirs[dir]
	if d == nil {
		d = &listing{}
		l.dirs[dir] = d
	}
	return d
}

// known notes that dir exists, or is about to be made.
func (l *Listings) known(dir string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for d := dir; !l.there[d]; d = path.Dir(d) {
		l.there[d] = true
	}
}

// load lists dir; d.mu is held.
func (l *Listings) load(ctx context.Context, dir string, d *listing) error {
	if d.loaded {
		return nil
	}
	entries, err := l.fs.ReadDir(ctx, dir)
	if err != nil && !errors.Is(err, ErrNotExist) {
		return err
	}
	entries = slices.DeleteFunc(entries, func(e Info) bool { return d.dropped[e.Name] })
	d.loaded, d.missing, d.entries = true, err != nil, slices.Clip(entries)
	d.byName = make(map[string]Info, len(entries))
	for _, e := range entries {
		d.byName[e.Name] = e
	}
	if !d.missing {
		l.known(dir)
	}
	return nil
}

func missing(p string) error { return fmt.Errorf("%w: %s", ErrNotExist, p) }

// Dir is FS.ReadDir, remembered.
func (l *Listings) Dir(ctx context.Context, dir string) ([]Info, error) {
	dir = path.Clean(dir)
	d := l.of(dir)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := l.load(ctx, dir, d); err != nil {
		return nil, err
	}
	if d.missing {
		return nil, missing(dir)
	}
	return d.entries, nil
}

// Stat is FS.Stat, from the folder's listing once a few of its files have
// been asked for. A listing only ever vouches for what is there: a name it
// lacks is asked for, since a disk may know it by another spelling.
func (l *Listings) Stat(ctx context.Context, p string) (Info, error) {
	dir, base := path.Split(p)
	dir = path.Clean(dir)
	d := l.of(dir)
	d.mu.Lock()
	if !d.loaded {
		if d.asked++; d.asked > fewStats {
			// A folder that cannot be listed may still hold files that can
			// be looked at.
			_ = l.load(ctx, dir, d)
		}
	}
	gone := d.loaded && d.missing
	info, ok := d.byName[base]
	d.mu.Unlock()
	switch {
	case gone:
		return Info{}, missing(p)
	case ok && !info.Link:
		return info, nil
	}
	return l.fs.Stat(ctx, p)
}

// Prime lists dirs, several at a time, calling done after each. A folder
// that cannot be listed is left for whoever asks for it.
func (l *Listings) Prime(ctx context.Context, dirs []string, workers int, done func()) {
	byDepth := map[int][]string{}
	seen := map[string]bool{}
	for _, d := range dirs {
		if d = path.Clean(d); !seen[d] {
			seen[d] = true
			n := strings.Count(d, "/")
			byDepth[n] = append(byDepth[n], d)
		}
	}
	depths := make([]int, 0, len(byDepth))
	for n := range byDepth {
		depths = append(depths, n)
	}
	slices.Sort(depths)
	// Parents first: nothing is asked about a folder in one that is not there.
	for _, n := range depths {
		next := make(chan string)
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				for dir := range next {
					d := l.of(dir)
					d.mu.Lock()
					if l.lacks(path.Dir(dir)) {
						d.loaded, d.missing = true, true
					} else {
						_ = l.load(ctx, dir, d)
					}
					d.mu.Unlock()
					if done != nil {
						done()
					}
				}
			})
		}
		for _, dir := range byDepth[n] {
			if ctx.Err() != nil {
				break
			}
			next <- dir
		}
		close(next)
		wg.Wait()
	}
}

// lacks says whether dir was listed and is not there.
func (l *Listings) lacks(dir string) bool {
	l.mu.Lock()
	d := l.dirs[dir]
	l.mu.Unlock()
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.loaded && d.missing
}

// Taken is the package's Taken, from the listings.
func (l *Listings) Taken(ctx context.Context, to, except string) error {
	entries, err := l.Dir(ctx, path.Dir(to))
	if err != nil && !errors.Is(err, ErrNotExist) {
		return err
	}
	_, err = takenIn(entries, to, except)
	return err
}

// MissingDirs is dir and its parents that do not exist yet, innermost first.
func (l *Listings) MissingDirs(ctx context.Context, dir string) ([]string, error) {
	var out []string
	for d := path.Clean(dir); d != "/" && d != "."; d = path.Dir(d) {
		l.mu.Lock()
		there := l.there[d]
		l.mu.Unlock()
		if there {
			break
		}
		if !l.lacks(d) {
			_, err := l.fs.Stat(ctx, d)
			if err == nil {
				l.known(d)
				break
			}
			if !errors.Is(err, ErrNotExist) {
				return nil, err
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// Add notes a file about to be made at p, and its folders.
func (l *Listings) Add(p string) {
	dir, base := path.Split(p)
	dir = path.Clean(dir)
	l.known(dir)
	d := l.of(dir)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.loaded {
		// Not in byName: its size and time are not known.
		d.missing, d.entries = false, append(slices.Clip(d.entries), Info{Name: base})
	}
}

// Drop notes that p is gone, or was not made after all.
func (l *Listings) Drop(p string) {
	dir, base := path.Split(p)
	d := l.of(path.Clean(dir))
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.loaded {
		if d.dropped == nil {
			d.dropped = map[string]bool{}
		}
		d.dropped[base] = true
		return
	}
	d.entries = slices.DeleteFunc(slices.Clone(d.entries), func(e Info) bool { return e.Name == base })
	delete(d.byName, base)
}

// Forget has dir listed again when next asked for.
func (l *Listings) Forget(dir string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.dirs, dir)
	delete(l.there, dir)
}
