package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Anastylosis/Apograph/internal/config"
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

// afterPlacing gives the placed files their metadata, then renames the
// selection's files on the destination by it.
func afterPlacing(ctx context.Context, env *steps.Env, cfg *config.Config, o *runOpts, inputs []plan.Input, placed []*steps.Item) (*meta.Result, int, error) {
	sources := map[string]server.Scene{}
	for _, in := range inputs {
		sources[in.Scene.ID] = in.Scene
	}
	var arrivals []meta.Arrival
	for _, it := range placed {
		arrivals = append(arrivals, meta.Arrival{Oshash: it.Oshash, Source: sources[it.SceneID]})
	}
	res, err := meta.Import(ctx, metaEnv(env, cfg, o.noIdentify), arrivals)
	if err != nil {
		return nil, 0, fmt.Errorf("metadata: %w", err)
	}
	renamed, err := replan(ctx, env, o.performers, o.studios, o.fallback)
	return res, renamed, err
}

// replan renames the selection's files on the destination from the
// destination's metadata. A name the destination does not know is skipped.
func replan(ctx context.Context, env *steps.Env, performers, studios []string, fallback string) (int, error) {
	if fallback == "" {
		fallback = append(append([]string{}, performers...), studios...)[0]
	}
	var known []plan.Input
	for _, p := range performers {
		in, err := selectScenes(ctx, env.Dst, []string{p}, nil, fallback)
		if err != nil && !errors.Is(err, server.ErrNotFound) {
			return 0, err
		}
		known = append(known, in...)
	}
	for _, s := range studios {
		in, err := selectScenes(ctx, env.Dst, nil, []string{s}, fallback)
		if err != nil && !errors.Is(err, server.ErrNotFound) {
			return 0, err
		}
		known = append(known, in...)
	}
	seen := map[string]bool{}
	var inputs []plan.Input
	for _, in := range known {
		if !seen[in.Scene.ID] {
			seen[in.Scene.ID] = true
			inputs = append(inputs, in)
		}
	}
	moved, err := steps.Replan(ctx, env, inputs)
	if errors.Is(err, plan.ErrDuplicates) {
		return 0, fmt.Errorf("replan skipped, names stay as planned from the source: %w", err)
	}
	return len(moved), err
}

func writeReport(ctx context.Context, env *steps.Env, cfg *config.Config, o *runOpts, started time.Time, rep *runReport) (string, error) {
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
		Started: started, Performers: o.performers, Studios: o.studios, Placed: rep.Placed, Renamed: rep.Renamed,
		Meta: rep.Meta, Boxes: boxes, UnidentifiedDir: cfg.Layout.UnidentifiedDir, Errors: rep.Errors,
	})
	if err := f.Close(); werr == nil {
		werr = err
	}
	return p, werr
}
