package steps

import (
	"context"
	"errors"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Anastylosis/Apograph/internal/files"
)

// LinkCounts is what Links did, or would do on a dry run. A video's
// subtitles have links of their own, counted like any other.
type LinkCounts struct {
	Made      int `json:"made"`
	Repointed int `json:"repointed"`
	Removed   int `json:"removed"`
	Kept      int `json:"kept"`
	// NotOurs are wanted names taken by files Apograph did not link.
	NotOurs []string `json:"not_ours,omitempty"`
	// Unreadable are library files that should have links but could not be
	// looked at: most often gone from the disk while the server lists them.
	Unreadable []string `json:"unreadable,omitempty"`
	// Acts are the changes one by one. Not in the JSON, where a first
	// rebuild would have thousands.
	Acts []LinkAct `json:"-"`
	// Done are those of Acts that were made.
	Done []LinkAct `json:"-"`
	// Changed counts the changes agreed did not hold.
	Changed int `json:"-"`
}

// LinkAct is one change to the link view.
type LinkAct struct {
	// Do is LinkMake, LinkRepoint or LinkRemove.
	Do   string
	Link string
	// File is the video or subtitle the link then leads to.
	File string
}

const (
	LinkMake    = "make"
	LinkRepoint = "repoint"
	LinkRemove  = "remove"
)

const manifestName = ".links.manifest"

// linking is one rebuild of the link view.
type linking struct {
	env  *Env
	root string
	disk *files.Listings
	// ours are the links in the manifest, want the links there should be,
	// each with the file it leads to.
	ours map[string]bool
	want map[string]string
	c    LinkCounts
	// kept are the links the new manifest lists, removed those taken away.
	kept    []string
	removed map[string]bool
	errs    []error
	// agreed, when set, says which changes may be made.
	agreed func(LinkAct) bool
}

// wanted notes a change, and says whether it is one to make.
func (l *linking) wanted(a LinkAct) bool {
	if l.agreed != nil && !l.agreed(a) {
		l.c.Changed++
		return false
	}
	l.c.Acts = append(l.c.Acts, a)
	return true
}

// Links makes the destination's link view under root match want (link
// path to video path), with a link for each subtitle beside a video. The
// links it made are listed in root/.links.manifest; only those are ever
// re-pointed or removed. New links are journaled; with no journal it only
// counts. When it is cut, the counts say nothing: they stop where it did.
func Links(ctx context.Context, env *Env, root string, want map[string]string) (LinkCounts, error) {
	return LinksAgreed(ctx, env, root, want, nil)
}

// LinksAgreed is Links, making only the changes agreed holds.
func LinksAgreed(ctx context.Context, env *Env, root string, want map[string]string, agreed func(LinkAct) bool) (LinkCounts, error) {
	l := &linking{env: env, root: root, agreed: agreed, disk: files.NewListings(env.DstFS), removed: map[string]bool{}}
	manifest := path.Join(root, manifestName)
	var err error
	if l.ours, err = readManifest(ctx, env.DstFS, manifest); err != nil {
		return l.c, err
	}
	l.prime(ctx, want)
	if l.want, err = spellLinks(ctx, l.disk, root, want); err != nil {
		return l.c, err
	}
	if err = l.addSubtitles(ctx); err != nil {
		return l.c, err
	}
	// First, so that a link whose name only changes its case finds it free.
	if err = l.removeStale(ctx); err != nil {
		return l.c, l.failed(err)
	}
	if err = l.make(ctx); err != nil {
		return l.c, l.failed(err)
	}
	if env.Journal == nil {
		return l.c, errors.Join(l.errs...)
	}
	return l.c, l.failed(nil)
}

// failed ends a rebuild that may have changed links: the manifest is
// written whatever happened, so that no link made is forgotten.
func (l *linking) failed(err error) error {
	errs := append(l.errs, err)
	if l.env.Journal != nil {
		// A cut must not leave the manifest behind the links.
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		errs = append(errs, writeManifest(ctx, l.env.DstFS, path.Join(l.root, manifestName), l.stillOurs()))
	}
	return errors.Join(errs...)
}

// prime lists the folders the rebuild will look into, several at a time:
// one after the other, over a network, they take minutes.
func (l *linking) prime(ctx context.Context, want map[string]string) {
	seen := map[string]bool{}
	var dirs []string
	add := func(d string) {
		if !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	above := strings.TrimSuffix(path.Clean(l.root), "/") + "/"
	links := func(p string) {
		d := path.Dir(p)
		for ; strings.HasPrefix(d, above); d = path.Dir(d) {
			add(d)
		}
		add(d)
	}
	for link, file := range want {
		links(link)
		add(path.Dir(file))
	}
	for link := range l.ours {
		links(link)
	}
	l.disk.Prime(ctx, dirs, lookers, l.env.progress("links: listing folders", len(dirs)))
}

// addSubtitles wants a link beside each video link for each subtitle beside
// the video.
func (l *linking) addSubtitles(ctx context.Context) error {
	for _, link := range slices.Sorted(maps.Keys(l.want)) {
		file := l.want[link]
		entries, err := l.disk.Dir(ctx, path.Dir(file))
		if err != nil {
			if fatal(ctx, err) {
				return err
			}
			// The video's own turn reports it.
			continue
		}
		// Not path.Ext(link): a video without an extension may have a dot
		// in its title.
		stem := link[:len(link)-len(path.Ext(file))]
		for _, suffix := range files.Sidecars(entries, file) {
			if to := stem + "." + suffix; l.want[to] == "" {
				l.want[to] = files.WithSuffix(file, suffix)
			}
		}
	}
	return nil
}

func (l *linking) removeStale(ctx context.Context) error {
	var acts []files.Act
	for _, link := range slices.Sorted(maps.Keys(l.ours)) {
		if _, ok := l.want[link]; ok {
			continue
		}
		_, err := l.disk.Stat(ctx, link)
		switch {
		case errors.Is(err, files.ErrNotExist):
			l.removed[link] = true
		case err != nil && fatal(ctx, err):
			return err
		case err != nil:
			l.errs = append(l.errs, err)
		case l.wanted(LinkAct{Do: LinkRemove, Link: link}):
			acts = append(acts, files.Act{Op: files.ActRemove, From: link})
		}
	}
	if l.env.Journal == nil {
		l.c.Removed = len(acts)
		return nil
	}
	var gone []string
	for group := range slices.Chunk(acts, linkGroup) {
		var stop error
		for i, err := range l.env.Journal.Group(ctx, "destination", l.env.DstFS, l.disk, group) {
			if err != nil {
				l.errs = append(l.errs, err)
				if fatal(ctx, err) {
					stop = err
				}
				continue
			}
			l.c.Removed++
			l.c.Done = append(l.c.Done, LinkAct{Do: LinkRemove, Link: group[i].From})
			l.removed[group[i].From] = true
			gone = append(gone, group[i].From)
		}
		if stop != nil {
			return stop
		}
	}
	return l.env.pruneAbove(ctx, "destination", l.env.DstFS, l.disk, gone, l.root)
}

// linkGroup is how many links one command makes or removes.
const linkGroup = 200

func (l *linking) make(ctx context.Context) error {
	type job struct {
		acts     []files.Act
		repoints bool
	}
	var jobs []job
	step := l.env.progress("links: comparing", len(l.want))
	for _, link := range slices.Sorted(maps.Keys(l.want)) {
		step()
		file := l.want[link]
		src, err := l.disk.Stat(ctx, file)
		if err != nil {
			if fatal(ctx, err) {
				return err
			}
			l.c.Unreadable = append(l.c.Unreadable, file)
			continue
		}
		have, err := l.disk.Stat(ctx, link)
		act := files.Act{Op: files.ActLink, From: file, To: link}
		switch {
		case err == nil && have.Size == src.Size && have.ModTime.Equal(src.ModTime):
			// Most likely the link already; but only a link of ours is ever
			// listed, so a copy of someone else's is never removed later.
			l.c.Kept++
			if l.ours[link] {
				l.kept = append(l.kept, link)
			}
		case err == nil && !l.ours[link]:
			l.c.NotOurs = append(l.c.NotOurs, link)
		case err == nil:
			if l.wanted(LinkAct{Do: LinkRepoint, Link: link, File: file}) {
				jobs = append(jobs, job{[]files.Act{{Op: files.ActRemove, From: link}, act}, true})
			}
		case errors.Is(err, files.ErrNotExist):
			if l.wanted(LinkAct{Do: LinkMake, Link: link, File: file}) {
				jobs = append(jobs, job{[]files.Act{act}, false})
			}
		case fatal(ctx, err):
			return err
		default:
			l.errs = append(l.errs, err)
		}
	}
	// One file often has several links and is unreadable once.
	l.c.Unreadable = slices.Compact(slices.Sorted(slices.Values(l.c.Unreadable)))
	count := func(j job) {
		if j.repoints {
			l.c.Repointed++
		} else {
			l.c.Made++
		}
	}
	if l.env.Journal == nil {
		for _, j := range jobs {
			count(j)
		}
		return nil
	}
	n := 0
	for group := range slices.Chunk(jobs, linkGroup) {
		var acts []files.Act
		var last []int // of each job
		for _, j := range group {
			acts = append(acts, j.acts...)
			last = append(last, len(acts)-1)
		}
		errs := l.env.Journal.Group(ctx, "destination", l.env.DstFS, l.disk, acts)
		for i, j := range group {
			if errs[last[i]] == nil {
				count(j)
				made := acts[last[i]]
				l.c.Done = append(l.c.Done, LinkAct{Do: map[bool]string{false: LinkMake, true: LinkRepoint}[j.repoints], Link: made.To, File: made.From})
				l.kept = append(l.kept, made.To)
			} else if j.repoints && errs[last[i]-1] == nil {
				l.removed[acts[last[i]].To] = true
			}
		}
		if err := errors.Join(errs...); err != nil {
			l.errs = append(l.errs, err)
			if stops(ctx, err) {
				return err
			}
		}
		n += len(group)
		l.env.logf("links: %d/%d", n, len(jobs))
	}
	return nil
}

// stillOurs is the manifest's new list: the links kept and made, and every
// other link of ours that was not removed.
func (l *linking) stillOurs() []string {
	listed := map[string]bool{}
	for _, link := range l.kept {
		listed[link] = true
	}
	for link := range l.ours {
		if !l.removed[link] {
			listed[link] = true
		}
	}
	return slices.Collect(maps.Keys(listed))
}

// spellLinks spells the links' folders as on disk, so a performer or
// studio named in another case never gets a second folder. It goes in
// order, so the spelling a new folder gets does not change between runs.
func spellLinks(ctx context.Context, disk *files.Listings, root string, want map[string]string) (map[string]string, error) {
	spelling := files.NewSpelling(disk)
	resolved := make(map[string]string, len(want))
	for _, link := range slices.Sorted(maps.Keys(want)) {
		r, err := spelling.Resolve(ctx, root, link)
		if err != nil {
			return nil, err
		}
		if _, dup := resolved[r]; !dup {
			resolved[r] = want[link]
		}
	}
	return resolved, nil
}

func readManifest(ctx context.Context, fs files.FS, manifest string) (map[string]bool, error) {
	ours := map[string]bool{}
	data, err := fs.ReadFile(ctx, manifest)
	if errors.Is(err, files.ErrNotExist) {
		// A crash between replacing the manifest and renaming it.
		data, err = fs.ReadFile(ctx, manifest+".new")
	}
	switch {
	case err == nil:
		for _, l := range strings.Split(string(data), "\n") {
			if l != "" {
				ours[l] = true
			}
		}
	case !errors.Is(err, files.ErrNotExist):
		return nil, err
	}
	return ours, nil
}

// writeManifest replaces the manifest: a new one is written beside it, the
// old one removed, and the new one renamed into place.
func writeManifest(ctx context.Context, fs files.FS, manifest string, links []string) error {
	sort.Strings(links)
	var b strings.Builder
	for _, l := range links {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	tmp := manifest + ".new"
	if err := fs.Remove(ctx, tmp); err != nil && !errors.Is(err, files.ErrNotExist) {
		return err
	}
	if err := fs.MkdirAll(ctx, path.Dir(manifest)); err != nil {
		return err
	}
	if err := fs.WriteFile(ctx, tmp, []byte(b.String())); err != nil {
		return err
	}
	if err := fs.Remove(ctx, manifest); err != nil && !errors.Is(err, files.ErrNotExist) {
		return err
	}
	return files.Move(ctx, fs, tmp, manifest)
}
