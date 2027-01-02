package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/meta"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/report"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/steps"
	"github.com/Anastylosis/Apograph/internal/text"
)

func metaEnv(env *steps.Env, cfg *config.Config, noIdentify bool) *meta.Env {
	var order []string
	for _, b := range cfg.Identify.StashBoxes {
		order = append(order, b.Endpoint)
	}
	return &meta.Env{
		Src: env.Src, Dst: env.Dst, BoxOrder: order, ExcludeGenders: cfg.Layout.ExcludeGenders,
		SkipMultipleTag: cfg.Identify.SkipMultipleTag, UnidentifiedDir: cfg.Layout.UnidentifiedDir,
		NoIdentify: noIdentify, Log: env.Log,
	}
}

// extrasReport is what the steps after the metadata did.
type extrasReport struct {
	Flatten   *meta.Flattened   `json:"flatten,omitempty"`
	Previews  int               `json:"previews_copied"`
	Generated int               `json:"generated_scenes"`
	Photos    *steps.PhotosDone `json:"photos,omitempty"`
	Links     *steps.LinkCounts `json:"links,omitempty"`
	// Skipped says why a configured step did not run.
	Skipped []string `json:"skipped,omitempty"`
}

// afterPlacing gives the placed files their metadata, flattens the studios,
// renames on the destination the files of every entry that got new ones,
// copies their previews and has the destination generate the rest.
func afterPlacing(ctx context.Context, env *steps.Env, cfg *config.Config, o bringOpts, sel *picked, placed []*steps.Item, rep *runReport) error {
	sources := map[string]server.Scene{}
	for _, in := range sel.Inputs {
		sources[in.Scene.ID] = in.Scene
	}
	var arrivals []meta.Arrival
	got := map[int]bool{}
	for _, it := range placed {
		// A file that replaced another joined its curated scene, which keeps
		// its own metadata.
		if it.Replaces == nil {
			arrivals = append(arrivals, meta.Arrival{Oshash: it.Oshash, Source: sources[it.SceneID]})
		}
		for _, i := range sel.Owners[it.SceneID] {
			got[i] = true
		}
	}
	menv := metaEnv(env, cfg, o.noIdentify)
	for _, p := range rep.Waiting {
		for _, i := range sel.Owners[p.SceneID] {
			got[i] = true
		}
	}
	arrivals, err := menv.Arrivals(ctx, rep.Waiting, arrivals)
	if err != nil {
		return fmt.Errorf("metadata: %w", err)
	}
	// Until it is over, the next run is to finish it.
	if err := env.Waiting.Write(arrivals); err != nil {
		return err
	}
	var errs []error
	res, err := meta.Import(ctx, menv, arrivals)
	if err != nil {
		errs = append(errs, fmt.Errorf("metadata: %w", err))
	}
	if res == nil || ctx.Err() != nil {
		return errors.Join(errs...)
	}
	if err := env.Waiting.Write(res.Unfinished); err != nil {
		return errors.Join(append(errs, err)...)
	}
	rep.Meta = res
	if cfg.Extras.Flatten && o.agreed == nil {
		f, err := meta.Flatten(ctx, env.Dst, cfg.Layout.Brands, cfg.Layout.BrandStudios, true)
		rep.Extras.Flatten = f
		if err != nil {
			errs = append(errs, fmt.Errorf("flatten: %w", err))
		}
	}
	var touched []list.Entry
	for i, e := range o.entries {
		if got[i] {
			touched = append(touched, e)
		}
	}
	rep.touched = touched
	if rep.Renames, err = replan(ctx, env, touched, o.agreed.renames(placed)); err != nil {
		errs = append(errs, err)
	}
	rep.Renamed = len(rep.Renames)
	for i := range rep.Renames {
		r := &rep.Renames[i]
		r.Older = !slices.ContainsFunc(placed, func(it *steps.Item) bool { return it.Oshash == r.oshash })
	}
	if ctx.Err() != nil {
		return errors.Join(errs...)
	}
	if cfg.Extras.Previews {
		if cfg.Source.Generated == "" || cfg.Destination.Generated == "" {
			rep.Extras.Skipped = append(rep.Extras.Skipped, "previews: source.generated and destination.generated are not both set")
		} else {
			var warning string
			rep.Extras.Previews, warning, err = steps.Previews(ctx, env, cfg.Source.Generated, cfg.Destination.Generated, placed)
			if err != nil {
				errs = append(errs, fmt.Errorf("previews: %w", err))
			}
			if warning != "" {
				rep.Extras.Skipped = append(rep.Extras.Skipped, "previews: "+warning)
			}
		}
	}
	if cfg.Extras.Generate && !o.noGenerate {
		ids := slices.Clone(rep.adopted)
		for _, sc := range res.Scenes {
			ids = append(ids, sc.ID)
		}
		env.Logf("generate: %s", text.Count(len(ids), "scene"))
		if err := env.Dst.Generate(ctx, ids); err != nil {
			errs = append(errs, fmt.Errorf("generate: %w", err))
		} else {
			rep.Extras.Generated = len(ids)
		}
	}
	return errors.Join(errs...)
}

// photos brings over the entries' photo sets.
func photos(ctx context.Context, env *steps.Env, p *steps.PhotoPlan, rep *runReport) error {
	if p == nil || len(p.Items) == 0 {
		return nil
	}
	done, err := steps.Photos(ctx, env, p)
	rep.Extras.Photos = &done
	if err != nil {
		return fmt.Errorf("photos: %w", err)
	}
	return nil
}

// planPhotos finds the entries' photo sets, when photos are set up.
func planPhotos(ctx context.Context, env *steps.Env, cfg *config.Config, entries []list.Entry, rep *runReport) (*steps.PhotoPlan, error) {
	ph := cfg.Extras.Photos
	if ph.Dir == "" {
		return nil, nil
	}
	if why, lacks := env.Dst.Lacks()[server.CapGalleries]; lacks {
		rep.Extras.Skipped = append(rep.Extras.Skipped, "photos: the destination server: "+why)
		return nil, nil
	}
	var owners []steps.PhotoOwner
	for _, e := range entries {
		owners = append(owners, steps.PhotoOwner{Name: e.Name(), Performer: e.Performer != ""})
	}
	p, err := steps.PlanPhotos(ctx, env, ph.From, ph.Dir, owners)
	if err != nil {
		return nil, fmt.Errorf("photos: %w", err)
	}
	return p, nil
}

// links rebuilds the destination's performer view from all its scenes.
func links(ctx context.Context, env *steps.Env, cfg *config.Config) (*steps.LinkCounts, error) {
	return linksAgreed(ctx, env, cfg, nil)
}

// linksAgreed is links, making only the changes agreed holds.
func linksAgreed(ctx context.Context, env *steps.Env, cfg *config.Config, agreed func(steps.LinkAct) bool) (*steps.LinkCounts, error) {
	scenes, err := env.Dst.AllScenes(ctx)
	if err != nil {
		return nil, fmt.Errorf("links: %w", err)
	}
	want := plan.Links(env.Rules, env.DstPaths, cfg.Extras.Links, env.WithoutReplaced(scenes))
	c, err := steps.LinksAgreed(ctx, env, cfg.Extras.Links, want, agreed)
	if err != nil {
		return &c, fmt.Errorf("links: %w", err)
	}
	return &c, nil
}

// replan renames the entries' files on the destination from the
// destination's metadata. A name the destination does not know is skipped.
// keep, when set, picks the renames to make.
func replan(ctx context.Context, env *steps.Env, entries []list.Entry, keep func([]plan.Row) []plan.Row) ([]rename, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	sel, err := selectEntries(ctx, env.Dst, entries, true, env.Log)
	if err != nil {
		return nil, err
	}
	rows, err := steps.PlanReplan(ctx, env, sel.Inputs)
	if errors.Is(err, plan.ErrDuplicates) {
		return nil, fmt.Errorf("replan skipped, names stay as planned from the source: %w", err)
	}
	if err != nil {
		return nil, err
	}
	if keep != nil {
		rows = keep(rows)
	}
	moved, err := steps.Rename(ctx, env, rows)
	out := make([]rename, len(moved))
	for i, r := range moved {
		out[i] = rename{From: r.Src, To: r.Dst, oshash: r.Oshash}
	}
	return out, err
}

// rename is a destination file the replan gave another name.
type rename struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Older means the file was on the destination before this run: the
	// replan covers every file of the entries that got new ones.
	Older  bool `json:"older,omitempty"`
	oshash string
}

func (r rename) String() string {
	s := r.From + " -> " + r.To
	if r.Older {
		s += " (already on the destination before this run)"
	}
	return s
}

func renameLines(rs []rename) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.String()
	}
	return out
}

func writeReport(ctx context.Context, env *steps.Env, cfg *config.Config, entries []list.Entry, started time.Time, rep *runReport) (string, error) {
	performers, studios := names(entries)
	boxes, err := env.Dst.StashBoxes(ctx)
	if err != nil {
		boxes = nil
	}
	if err := os.MkdirAll(cfg.Reports, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(cfg.Reports, "run-"+started.UTC().Format("20060102T150405Z")+".md")
	f, err := os.Create(p)
	if err != nil {
		return "", err
	}
	werr := report.Write(f, &report.Run{
		Started: started, Performers: performers, Studios: studios, Placed: rep.Placed, Renamed: renameLines(rep.Renames),
		Meta: rep.Meta, Boxes: boxes, UnidentifiedDir: cfg.Layout.UnidentifiedDir, Errors: rep.Errors,
		Extras: extrasLines(rep.Extras), Flatten: rep.Extras.Flatten,
		Moved: moveLine(rep.Move), Kept: slices.Concat(keptLines(rep.Move), staleLines(rep.Stale), heldLines(rep.Held)),
		Same: sameLines(rep.Same), Replaced: rep.Replaced,
	})
	if err := f.Close(); werr == nil {
		werr = err
	}
	return p, werr
}

func extrasLines(x extrasReport) []string {
	x.Flatten = nil
	var b strings.Builder
	printExtras(&b, x)
	if b.Len() == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
}
