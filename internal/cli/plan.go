package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/stashbox"
	"github.com/Anastylosis/Apograph/internal/text"
)

type planOpts struct {
	selFlags
	side string
	out  string
}

func newPlanCmd(g *globals) *cobra.Command {
	o := &planOpts{}
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Show where each file of a selection would go; changes nothing",
		Long: "Plan the names of every file of the scenes selected by --performer and --studio " +
			"(studios include their sub-studios), or by the whole list without them, using the " +
			"naming rules in the config's layout section. Prints a TSV: scene_id, src, dst, note, " +
			"size, oshash, stashdb_id.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runPlan(cmd, g, o) },
	}
	f := cmd.Flags()
	f.StringVar(&o.side, "side", "destination", "library to read: source or destination")
	o.add(f)
	f.StringVarP(&o.out, "out", "o", "", "write the TSV here instead of stdout")
	return cmd
}

func runPlan(cmd *cobra.Command, g *globals, o *planOpts) error {
	cfg, err := g.load()
	if err != nil {
		return err
	}
	entries, fromList, err := o.entriesOrList(cfg)
	if err != nil {
		return err
	}
	var side config.Side
	switch o.side {
	case "source":
		side = cfg.Source
	case "destination":
		side = cfg.Destination
	default:
		return fmt.Errorf("--side must be source or destination, not %q", o.side)
	}
	rules, err := plan.RulesFrom(cfg.Layout)
	if err != nil {
		return err
	}
	if rules.DestRoot == "" {
		return errors.New("layout.dest_root is not set")
	}
	durations, err := durationsFor(cfg)
	if err != nil {
		return err
	}
	paths, err := pathmap.New(side.Paths)
	if err != nil {
		return fmt.Errorf("%s.paths: %w", o.side, err)
	}
	ctx := cmd.Context()
	var srv server.Server
	if o.side == "destination" {
		srv, err = dialDestination(ctx, cfg, paths, g.prompter())
	} else {
		srv, err = dialServer(ctx, o.side, side.Server, g.prompter())
	}
	if err != nil {
		return err
	}
	sel, err := selectEntries(ctx, srv, entries, fromList, cmd.ErrOrStderr())
	if err != nil {
		return err
	}
	for _, e := range sel.Missing {
		fmt.Fprintf(cmd.ErrOrStderr(), "the %s has no %s\n", o.side, e)
	}
	inputs := sel.Inputs
	p, err := plan.Make(ctx, rules, paths, inputs, durations)
	if err != nil {
		return err
	}

	w := cmd.OutOrStdout()
	if o.out != "" {
		f, err := os.Create(o.out)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		w = f
	}
	if g.json && o.out == "" {
		if err := writeJSON(w, p.Rows); err != nil {
			return err
		}
	} else if err := p.WriteTSV(w); err != nil {
		return err
	}
	summarize(cmd.ErrOrStderr(), len(inputs), p)
	return nil
}

// durationsFor reads the duplicate check's stash-box, when one is set.
func durationsFor(cfg *config.Config) (plan.Durations, error) {
	endpoint := cfg.Layout.DuplicatesBox
	if endpoint == "" {
		return nil, nil
	}
	box, ok := cfg.StashBox(endpoint)
	if !ok {
		return nil, fmt.Errorf("layout.duplicates_box %s is not in identify.stash_boxes", endpoint)
	}
	key, err := box.Key()
	if err != nil {
		return nil, fmt.Errorf("identify.stash_boxes %s: %w", endpoint, err)
	}
	c := &stashbox.Client{Endpoint: endpoint, APIKey: key}
	return func(ctx context.Context, _ string, ids []string) (map[string]int, error) {
		return c.Durations(ctx, ids)
	}, nil
}

func summarize(w io.Writer, scenes int, p *plan.Plan) {
	moves := 0
	notes := map[string]int{}
	for _, r := range p.Rows {
		if r.Moves() {
			moves++
		}
		for _, n := range r.Notes {
			n, _, _ = strings.Cut(n, "(")
			notes[n]++
		}
	}
	keys := make([]string, 0, len(notes))
	for k := range notes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", k, notes[k]))
	}
	fmt.Fprintf(w, "%s, %s, %d to move", text.Count(scenes, "scene"), text.Count(len(p.Rows), "file"), moves)
	if len(parts) > 0 {
		fmt.Fprintf(w, "; %s", strings.Join(parts, ", "))
	}
	fmt.Fprintln(w)
}
