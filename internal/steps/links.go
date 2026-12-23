package steps

import (
	"context"
	"errors"
	"path"
	"sort"
	"strings"

	"github.com/Anastylosis/Apograph/internal/files"
)

// LinkCounts is what Links did, or would do on a dry run.
type LinkCounts struct {
	Made      int `json:"made"`
	Repointed int `json:"repointed"`
	Removed   int `json:"removed"`
	Kept      int `json:"kept"`
	// NotOurs are wanted names taken by files Apograph did not link.
	NotOurs []string `json:"not_ours,omitempty"`
}

const manifestName = ".links.manifest"

// Links makes the destination's link view under root match want (link
// path to file path). The links it made are listed in root/.links.manifest;
// only those are ever re-pointed or removed. New links are journaled; with
// no journal it only counts.
func Links(ctx context.Context, env *Env, root string, want map[string]string) (LinkCounts, error) {
	var c LinkCounts
	fs := env.DstFS
	manifest := path.Join(root, manifestName)
	ours, err := readManifest(ctx, fs, manifest)
	if err != nil {
		return c, err
	}
	dry := env.Journal == nil

	want, err = spellLinks(ctx, fs, root, want)
	if err != nil {
		return c, err
	}
	links := make([]string, 0, len(want))
	for l := range want {
		links = append(links, l)
	}
	sort.Strings(links)
	var errs []error
	var kept []string
	for _, l := range links {
		src, err := fs.Stat(ctx, want[l])
		if err != nil {
			continue
		}
		have, err := fs.Stat(ctx, l)
		switch {
		case err == nil && have.Size == src.Size && have.ModTime.Equal(src.ModTime):
			// Most likely the link already; but only a link of ours is ever
			// listed, so a copy of someone else's is never removed later.
			c.Kept++
			if ours[l] {
				kept = append(kept, l)
			}
			continue
		case err == nil && !ours[l]:
			c.NotOurs = append(c.NotOurs, l)
			continue
		case err == nil:
			c.Repointed++
			if !dry {
				if err := fs.Remove(ctx, l); err != nil {
					errs = append(errs, err)
					continue
				}
			}
		case errors.Is(err, files.ErrNotExist):
			c.Made++
		default:
			errs = append(errs, err)
			continue
		}
		if !dry {
			if err := env.Journal.Link(ctx, "destination", fs, want[l], l); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		kept = append(kept, l)
	}

	removed := map[string]bool{}
	var stale []string
	for l := range ours {
		if _, ok := want[l]; !ok {
			stale = append(stale, l)
		}
	}
	sort.Strings(stale)
	for _, l := range stale {
		if _, err := fs.Stat(ctx, l); err != nil {
			continue
		}
		c.Removed++
		if dry {
			continue
		}
		if err := fs.Remove(ctx, l); err != nil {
			errs = append(errs, err)
			continue
		}
		removed[l] = true
		for d := path.Dir(l); strings.HasPrefix(d, strings.TrimSuffix(root, "/")+"/"); d = path.Dir(d) {
			if fs.Remove(ctx, d) != nil {
				break
			}
		}
	}
	if dry {
		return c, errors.Join(errs...)
	}
	if err := writeManifest(ctx, fs, manifest, stillOurs(ctx, fs, ours, kept, removed)); err != nil {
		errs = append(errs, err)
	}
	return c, errors.Join(errs...)
}

// spellLinks spells the links' folders as on disk, so a performer or
// studio named in another case never gets a second folder. It goes in
// order, so the spelling a new folder gets does not change between runs.
func spellLinks(ctx context.Context, fs files.FS, root string, want map[string]string) (map[string]string, error) {
	planned := make([]string, 0, len(want))
	for l := range want {
		planned = append(planned, l)
	}
	sort.Strings(planned)
	spelling := files.NewSpelling(fs)
	resolved := make(map[string]string, len(want))
	for _, l := range planned {
		r, err := spelling.Resolve(ctx, root, l)
		if err != nil {
			return nil, err
		}
		if _, dup := resolved[r]; !dup {
			resolved[r] = want[l]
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

// stillOurs is kept plus every link of ours an error left in place.
func stillOurs(ctx context.Context, fs files.FS, ours map[string]bool, kept []string, removed map[string]bool) []string {
	listed := map[string]bool{}
	for _, l := range kept {
		listed[l] = true
	}
	for l := range ours {
		if listed[l] || removed[l] {
			continue
		}
		if _, err := fs.Stat(ctx, l); err == nil {
			kept = append(kept, l)
		}
	}
	return kept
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
