package steps

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/plan"
)

// PhotoOwner is a list name whose photo sets come over: a performer, or
// a studio.
type PhotoOwner struct {
	Name      string
	Performer bool
}

// PhotoPlan is the photo sets to bring over.
type PhotoPlan struct {
	Items []Item `json:"items"`
	// Present are sets already on the destination.
	Present int `json:"present"`
	// NoImages are zips with no image in them (an ebook, a video pack).
	NoImages int `json:"no_images"`
	owners   []PhotoOwner
	dir      string
	placed   []*Item
}

// Placed are the sets Photos brought over.
func (p *PhotoPlan) Placed() []*Item { return p.placed }

// Bytes is what the plan copies; none for a nil plan.
func (p *PhotoPlan) Bytes() int64 {
	if p == nil {
		return 0
	}
	var n int64
	for _, it := range p.Items {
		if it.Conflict == "" && !it.InStaging {
			n += it.Size
		}
	}
	return n
}

var imageExt = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".avif": true, ".jxl": true}

// PlanPhotos finds each owner's photo sets: the zip and cbz files with
// images in them under <from>/<name>/, in any subfolder. A set found twice
// (same name and size) comes over once. Each goes to <dir>/<name>/<file>,
// numbered when two differ but share a name.
func PlanPhotos(ctx context.Context, env *Env, from []string, dir string, owners []PhotoOwner) (*PhotoPlan, error) {
	p := &PhotoPlan{owners: owners, dir: dir}
	onDst := files.NewListings(env.DstFS)
	spelling := files.NewSpelling(onDst)
	for _, o := range owners {
		var found []string
		sizes := map[string]int64{}
		roots := map[string]string{}
		for _, root := range from {
			err := walk(ctx, env.SrcFS, path.Join(root, o.Name), func(f string, info files.Info) {
				found = append(found, f)
				sizes[f] = info.Size
				roots[f] = root
			})
			if err != nil {
				return nil, err
			}
		}
		sort.Strings(found)
		seen, used := map[string]bool{}, map[string]bool{}
		for _, f := range found {
			base := path.Base(f)
			key := fmt.Sprintf("%s\x00%d", plan.Fold(base), sizes[f])
			if seen[key] {
				continue
			}
			n, err := countImages(ctx, env.SrcFS, f, sizes[f])
			if err != nil {
				return nil, err
			}
			if n == 0 {
				p.NoImages++
				continue
			}
			seen[key] = true
			name := base
			ext := path.Ext(base)
			for i := 2; used[plan.Fold(name)]; i++ {
				name = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(base, ext), i, ext)
			}
			used[plan.Fold(name)] = true
			dst, err := spelling.Resolve(ctx, dir, path.Join(dir, plan.Clean(o.Name), name))
			if err != nil {
				return nil, err
			}
			if info, err := onDst.Stat(ctx, dst); err == nil && info.Size == sizes[f] {
				p.Present++
				continue
			}
			rel := strings.TrimPrefix(strings.TrimPrefix(f, strings.TrimSuffix(roots[f], "/")), "/")
			it := Item{Row: plan.Row{Src: f, Dst: dst, Size: sizes[f]}, Root: roots[f], Rel: rel, Staged: path.Join(env.stagingFor(roots[f]), rel)}
			if it.Conflict, err = conflict(ctx, onDst, dst); err != nil {
				return nil, err
			}
			if info, err := env.DstFS.Stat(ctx, it.Staged); err == nil && info.Size == it.Size {
				it.InStaging = true
			}
			p.Items = append(p.Items, it)
		}
	}
	return p, nil
}

// walk calls fn for every zip and cbz under dir, skipping hidden and NAS
// system folders (".x", "@x").
func walk(ctx context.Context, fs files.FS, dir string, fn func(string, files.Info)) error {
	entries, err := fs.ReadDir(ctx, dir)
	if errors.Is(err, files.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := path.Join(dir, e.Name)
		switch {
		case strings.HasPrefix(e.Name, ".") || strings.HasPrefix(e.Name, "@"):
		case e.IsDir:
			if err := walk(ctx, fs, p, fn); err != nil {
				return err
			}
		case strings.EqualFold(path.Ext(e.Name), ".zip") || strings.EqualFold(path.Ext(e.Name), ".cbz"):
			fn(p, e)
		}
	}
	return nil
}

type remoteFile struct {
	ctx  context.Context
	fs   files.FS
	path string
	size int64
}

func (r remoteFile) ReadAt(b []byte, off int64) (int, error) {
	if off >= r.size {
		return 0, io.EOF
	}
	n := int(min(int64(len(b)), r.size-off))
	data, err := r.fs.ReadAt(r.ctx, r.path, off, n)
	if err != nil {
		return 0, err
	}
	copy(b, data)
	if n < len(b) {
		return n, io.EOF
	}
	return n, nil
}

// countImages reads the zip's directory, not its contents. A file that is
// not a readable zip has no images.
func countImages(ctx context.Context, fs files.FS, p string, size int64) (int, error) {
	z, err := zip.NewReader(remoteFile{ctx, fs, p, size}, size)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if fatal(ctx, err) {
			return 0, err
		}
		return 0, nil
	}
	n := 0
	for _, f := range z.File {
		if imageExt[strings.ToLower(path.Ext(f.Name))] {
			n++
		}
	}
	return n, nil
}

// PhotosDone is what Photos did.
type PhotosDone struct {
	Placed    int `json:"placed"`
	Galleries int `json:"galleries"`
	Images    int `json:"images"`
}

// Photos copies and places the planned sets, has the destination scan the
// folders that got new ones, and tags the galleries and images of each
// owner that got some with the owner.
func Photos(ctx context.Context, env *Env, p *PhotoPlan) (PhotosDone, error) {
	var done PhotosDone
	var errs []error
	ready, err := Copy(ctx, env, &Selection{Items: p.Items})
	if err != nil {
		errs = append(errs, err)
		if ctx.Err() != nil {
			return done, errors.Join(errs...)
		}
	}
	placed, err := Place(ctx, env, ready)
	done.Placed, p.placed = len(placed), placed
	if err != nil {
		errs = append(errs, err)
	}
	var scan []string
	seen := map[string]bool{}
	got := map[string]bool{}
	for _, it := range placed {
		got[path.Dir(it.Dst)] = true
		d := env.DstPaths.ToServer(path.Dir(it.Dst))
		if !seen[d] {
			seen[d] = true
			scan = append(scan, d)
		}
	}
	sort.Strings(scan)
	if err := env.Dst.Scan(ctx, scan); err != nil {
		return done, errors.Join(append(errs, fmt.Errorf("destination scan: %w", err))...)
	}
	for _, o := range p.owners {
		d := path.Join(p.dir, plan.Clean(o.Name))
		if !got[d] {
			continue
		}
		performer, studio := o.Name, ""
		if !o.Performer {
			performer, studio = "", o.Name
		}
		g, i, err := env.Dst.TagGalleries(ctx, env.DstPaths.ToServer(d), performer, studio)
		if err != nil {
			errs = append(errs, fmt.Errorf("tagging %s's galleries: %w", o.Name, err))
			continue
		}
		done.Galleries += g
		done.Images += i
	}
	return done, errors.Join(errs...)
}
