package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/meta"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/report"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/steps"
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

// afterPlacing gives the placed files their metadata, then renames on the
// destination the files of every entry that got new ones.
func afterPlacing(ctx context.Context, env *steps.Env, cfg *config.Config, noIdentify bool, entries []list.Entry, sel *picked, placed []*steps.Item) (*meta.Result, int, error) {
	sources := map[string]server.Scene{}
	for _, in := range sel.Inputs {
		sources[in.Scene.ID] = in.Scene
	}
	var arrivals []meta.Arrival
	got := map[int]bool{}
	for _, it := range placed {
		arrivals = append(arrivals, meta.Arrival{Oshash: it.Oshash, Source: sources[it.SceneID]})
		for _, i := range sel.Owners[it.SceneID] {
			got[i] = true
		}
	}
	res, err := meta.Import(ctx, metaEnv(env, cfg, noIdentify), arrivals)
	if err != nil {
		return nil, 0, fmt.Errorf("metadata: %w", err)
	}
	var touched []list.Entry
	for i, e := range entries {
		if got[i] {
			touched = append(touched, e)
		}
	}
	renamed, err := replan(ctx, env, touched)
	return res, renamed, err
}

// replan renames the entries' files on the destination from the
// destination's metadata. A name the destination does not know is skipped.
func replan(ctx context.Context, env *steps.Env, entries []list.Entry) (int, error) {
	if len(entries) == 0 {
		return 0, nil
	}
	sel, err := selectEntries(ctx, env.Dst, entries, true)
	if err != nil {
		return 0, err
	}
	moved, err := steps.Replan(ctx, env, sel.Inputs)
	if errors.Is(err, plan.ErrDuplicates) {
		return 0, fmt.Errorf("replan skipped, names stay as planned from the source: %w", err)
	}
	return len(moved), err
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
		Started: started, Performers: performers, Studios: studios, Placed: rep.Placed, Renamed: rep.Renamed,
		Meta: rep.Meta, Boxes: boxes, UnidentifiedDir: cfg.Layout.UnidentifiedDir, Errors: rep.Errors,
	})
	if err := f.Close(); werr == nil {
		werr = err
	}
	return p, werr
}
