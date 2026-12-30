package cli

import (
	"context"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/steps"
)

// agreement is what a preview showed and a person agreed to. The run that
// carries it out plans afresh, and then touches only what comes out just as
// it was: the same files, of the same size and time, going to the same
// names, replacing the same files.
type agreement struct {
	// items and photos are the files to bring over, by source path.
	items, photos map[string]steps.Item
	// aside are the originals to quarantine without copying anything: the
	// destination has them, or keeps another encode.
	aside map[string]steps.Check
	// stamps are the size and time of every file above.
	stamps map[place]files.Info
	// changed are the source paths left alone after all.
	changed map[string]bool
}

type place struct{ side, path string }

// originals are an item's video and subtitles on the source.
func originals(it steps.Item) []string {
	out := []string{it.Src}
	for _, sc := range it.Sidecars {
		out = append(out, path.Join(it.Root, sc.Rel))
	}
	return out
}

func newAgreement(ctx context.Context, env *steps.Env, sel *steps.Selection, photos *steps.PhotoPlan, move *moveReport) (*agreement, error) {
	a := &agreement{items: map[string]steps.Item{}, photos: map[string]steps.Item{}, aside: map[string]steps.Check{}, changed: map[string]bool{}}
	for _, it := range sel.Items {
		if it.Conflict == "" {
			a.items[it.Src] = it
		}
	}
	if photos != nil {
		for _, it := range photos.Items {
			if it.Conflict == "" {
				a.photos[it.Src] = it
			}
		}
	}
	for _, c := range move.Checks {
		if c.Verified() {
			a.aside[c.Src] = c
		}
	}
	var err error
	a.stamps, err = stampsOf(ctx, env, a.places())
	return a, err
}

// only is a without the files whose source path keep does not hold.
func (a *agreement) only(keep map[string]bool) *agreement {
	out := *a
	out.items, out.photos, out.aside, out.changed = maps.Clone(a.items), maps.Clone(a.photos), maps.Clone(a.aside), map[string]bool{}
	maps.DeleteFunc(out.items, func(src string, _ steps.Item) bool { return !keep[src] })
	maps.DeleteFunc(out.photos, func(src string, _ steps.Item) bool { return !keep[src] })
	maps.DeleteFunc(out.aside, func(src string, _ steps.Check) bool { return !keep[src] })
	return &out
}

func placesOfItem(it steps.Item) []place {
	var out []place
	for _, p := range originals(it) {
		out = append(out, place{"source", p})
	}
	if it.Replaces != nil {
		out = append(out, place{"destination", it.Replaces.Destination.Path})
	}
	return out
}

func placesOfCheck(c steps.Check) []place {
	out := []place{{"source", c.Src}, {"destination", c.Dst}}
	for _, p := range slices.Concat(c.Sidecars, c.Bring) {
		out = append(out, place{"source", p})
	}
	return out
}

func (a *agreement) places() []place {
	var out []place
	for _, items := range []map[string]steps.Item{a.items, a.photos} {
		for _, it := range items {
			out = append(out, placesOfItem(it)...)
		}
	}
	for _, c := range a.aside {
		out = append(out, placesOfCheck(c)...)
	}
	return out
}

// stampWorkers is how many folders are listed at once for the stamps.
const stampWorkers = 8

// stampsOf looks at places; one that is not there gets an empty stamp.
func stampsOf(ctx context.Context, env *steps.Env, places []place) (map[place]files.Info, error) {
	disks := map[string]*files.Listings{"source": files.NewListings(env.SrcFS), "destination": files.NewListings(env.DstFS)}
	dirs := map[string][]string{}
	for _, p := range places {
		dirs[p.side] = append(dirs[p.side], path.Dir(p.path))
	}
	for side, disk := range disks {
		disk.Prime(ctx, dirs[side], stampWorkers, nil)
	}
	out := map[place]files.Info{}
	for _, p := range places {
		if _, ok := out[p]; ok || p.path == "" {
			continue
		}
		info, err := disks[p.side].Stat(ctx, p.path)
		if err != nil && !errors.Is(err, files.ErrNotExist) {
			return nil, err
		}
		out[p] = files.Info{Size: info.Size, ModTime: info.ModTime}
	}
	return out, nil
}

// unchanged says whether places still have the stamps of the preview.
func (a *agreement) unchanged(now map[place]files.Info, places []place) bool {
	return !slices.ContainsFunc(places, func(p place) bool {
		was, is := a.stamps[p], now[p]
		return was.Size != is.Size || !was.ModTime.Equal(is.ModTime)
	})
}

func sameItem(a, b steps.Item) bool {
	if a.SceneID != b.SceneID || a.Src != b.Src || a.Dst != b.Dst || a.Size != b.Size || a.Oshash != b.Oshash || a.Conflict != b.Conflict ||
		!slices.Equal(a.Sidecars, b.Sidecars) || (a.Replaces == nil) != (b.Replaces == nil) {
		return false
	}
	if a.Replaces == nil {
		return true
	}
	x, y := a.Replaces, b.Replaces
	return x.Destination.Path == y.Destination.Path && x.Destination.Oshash == y.Destination.Oshash && x.DestinationScene == y.DestinationScene
}

// hold takes out of a fresh selection all that the preview did not show, or
// showed otherwise.
func (a *agreement) hold(ctx context.Context, env *steps.Env, sel *steps.Selection, photos *steps.PhotoPlan) error {
	now, err := stampsOf(ctx, env, a.places())
	if err != nil {
		return err
	}
	left := map[string]bool{}
	keep := func(items []steps.Item, agreed map[string]steps.Item) []steps.Item {
		var out []steps.Item
		for _, it := range items {
			if was, ok := agreed[it.Src]; ok && sameItem(was, it) && a.unchanged(now, placesOfItem(was)) {
				out = append(out, it)
				left[it.Src] = true
			}
		}
		return out
	}
	sel.Items = keep(sel.Items, a.items)
	if photos != nil {
		photos.Items = keep(photos.Items, a.photos)
	}
	stays := func(src string) bool {
		c, ok := a.aside[src]
		if !ok || !a.unchanged(now, placesOfCheck(c)) {
			return true
		}
		left[src] = true
		return false
	}
	sel.Present = slices.DeleteFunc(sel.Present, func(r plan.Row) bool { return stays(r.Src) })
	sel.Same = slices.DeleteFunc(sel.Same, func(s steps.SameScene) bool { return undecided(s) || stays(s.Source.Path) })
	for _, p := range a.places() {
		if p.side == "source" && (a.has(p.path)) && !left[p.path] {
			a.changed[p.path] = true
		}
	}
	return nil
}

func (a *agreement) has(src string) bool {
	_, item := a.items[src]
	_, photo := a.photos[src]
	_, aside := a.aside[src]
	return item || photo || aside
}

// confirm looks at the originals once more before they go to quarantine: a
// copy may have taken hours. One that is not as agreed stays.
func (a *agreement) confirm(ctx context.Context, env *steps.Env, checks []steps.Check) error {
	var places []place
	for _, c := range checks {
		places = append(places, placesOfCheck(a.aside[c.Src])...)
		if it, ok := a.items[c.Src]; ok {
			places = append(places, placesOfItem(it)...)
		}
	}
	places = slices.DeleteFunc(places, func(p place) bool { return p.path == "" })
	now, err := stampsOf(ctx, env, places)
	if err != nil {
		return err
	}
	for i := range checks {
		c := &checks[i]
		if !c.Verified() {
			continue
		}
		if it, ok := a.items[c.Src]; ok {
			subs := originals(it)[1:]
			// A subtitle that turned up since stays behind.
			for _, list := range []*[]string{&c.Sidecars, &c.Bring} {
				*list = slices.DeleteFunc(slices.Clone(*list), func(p string) bool {
					if slices.Contains(subs, p) {
						return false
					}
					c.Left = append(c.Left, p)
					return true
				})
			}
			if a.unchanged(now, sources(placesOfItem(it))) {
				continue
			}
		} else if was, ok := a.aside[c.Src]; ok && sameCheck(was, *c, a.stamps) {
			want := placesOfCheck(was)
			if a.stamps[place{"destination", was.Dst}] == (files.Info{}) {
				want = sources(want)
			}
			if a.unchanged(now, want) {
				continue
			}
		}
		c.Problem = "it is not as the preview showed it"
		a.changed[c.Src] = true
	}
	return nil
}

func sources(places []place) []place {
	return slices.DeleteFunc(slices.Clone(places), func(p place) bool { return p.side != "source" })
}

func sameCheck(was, is steps.Check, stamps map[place]files.Info) bool {
	sorted := func(s []string) string { return strings.Join(slices.Sorted(slices.Values(s)), "\x00") }
	// A file that came over in this run may have got another name since.
	came := stamps[place{"destination", was.Dst}] == (files.Info{})
	return was.Oshash == is.Oshash && was.Size == is.Size && was.Instead == is.Instead && (came || was.Dst == is.Dst) &&
		sorted(was.Sidecars) == sorted(is.Sidecars) && sorted(was.Bring) == sorted(is.Bring)
}

// renames keeps to the files of this run: a replan otherwise renames every
// file of an entry that got new ones. Without an agreement it is nil.
func (a *agreement) renames(placed []*steps.Item) func([]plan.Row) []plan.Row {
	if a == nil {
		return nil
	}
	return func(rows []plan.Row) []plan.Row {
		return slices.DeleteFunc(slices.Clone(rows), func(r plan.Row) bool {
			return !slices.ContainsFunc(placed, func(it *steps.Item) bool { return it.Oshash == r.Oshash })
		})
	}
}
