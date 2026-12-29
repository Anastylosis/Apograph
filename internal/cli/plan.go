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
	"github.com/Anastylosis/Apograph/internal/list"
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
	sel, p, err := planEntries(cmd.Context(), cfg, planAsk{
		side: o.side, entries: entries, tolerate: fromList, log: cmd.ErrOrStderr(),
		server: func(ctx context.Context) (server.Server, error) { return dialSide(ctx, cfg, o.side, g.prompter()) },
	})
	if sel != nil {
		for _, e := range sel.Missing {
			fmt.Fprintf(cmd.ErrOrStderr(), "the %s has no %s\n", o.side, e)
		}
	}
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
	summarize(cmd.ErrOrStderr(), len(sel.Inputs), p)
	return nil
}

// planAsk is what to plan, and how to reach it.
type planAsk struct {
	// side is the library read: source or destination.
	side    string
	entries []list.Entry
	// tolerate lists the names the server does not know instead of failing.
	tolerate bool
	log      io.Writer
	server   func(context.Context) (server.Server, error)
	// durations, if set, is asked instead of durationsFor.
	durations func(context.Context) (plan.Durations, error)
	// clean, if set, may change each scene before it is planned.
	clean func(*server.Scene)
}

// planEntries plans the names of every file the entries select. The
// selection is returned with the error when only the planning failed.
func planEntries(ctx context.Context, cfg *config.Config, o planAsk) (*picked, *plan.Plan, error) {
	var side config.Side
	switch o.side {
	case "source":
		side = cfg.Source
	case "destination":
		side = cfg.Destination
	default:
		return nil, nil, fmt.Errorf("--side must be source or destination, not %q", o.side)
	}
	rules, err := plan.RulesFrom(cfg.Layout)
	if err != nil {
		return nil, nil, err
	}
	if rules.DestRoot == "" {
		return nil, nil, errors.New("layout.dest_root is not set")
	}
	if o.durations == nil {
		o.durations = func(context.Context) (plan.Durations, error) { return durationsFor(cfg) }
	}
	durations, err := o.durations(ctx)
	if err != nil {
		return nil, nil, err
	}
	paths, err := pathmap.New(side.Paths)
	if err != nil {
		return nil, nil, fmt.Errorf("%s.paths: %w", o.side, err)
	}
	srv, err := o.server(ctx)
	if err != nil {
		return nil, nil, err
	}
	sel, err := selectEntries(ctx, srv, o.entries, o.tolerate, o.log)
	if err != nil {
		return nil, nil, err
	}
	for i := range sel.Inputs {
		if o.clean != nil {
			o.clean(&sel.Inputs[i].Scene)
		}
	}
	p, err := plan.Make(ctx, rules, paths, sel.Inputs, durations)
	return sel, p, err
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
