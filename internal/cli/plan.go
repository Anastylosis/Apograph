package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/stashbox"
)

type planOpts struct {
	side       string
	performers []string
	studios    []string
	fallback   string
	out        string
}

func newPlanCmd(g *globals) *cobra.Command {
	o := &planOpts{}
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Show where each file of a selection would go; changes nothing",
		Long: "Plan the names of every file of the scenes selected by --performer and --studio " +
			"(studios include their sub-studios), using the naming rules in the config's layout " +
			"section. Prints a TSV: scene_id, src, dst, note, size, oshash, stashdb_id.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runPlan(cmd, g, o) },
	}
	f := cmd.Flags()
	f.StringVar(&o.side, "side", "destination", "library to read: source or destination")
	f.StringArrayVar(&o.performers, "performer", nil, "select a performer's scenes (repeatable)")
	f.StringArrayVar(&o.studios, "studio", nil, "select a studio's scenes, sub-studios included (repeatable)")
	f.StringVar(&o.fallback, "fallback", "", "top folder for scenes with no studio (default: the first name selected)")
	f.StringVarP(&o.out, "out", "o", "", "write the TSV here instead of stdout")
	return cmd
}

func runPlan(cmd *cobra.Command, g *globals, o *planOpts) error {
	if len(o.performers)+len(o.studios) == 0 {
		return errors.New("select something with --performer or --studio")
	}
	cfg, err := g.load()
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
	srv, err := openServer(ctx, o.side, side.Server, g.prompter())
	if err != nil {
		return err
	}
	fallback := o.fallback
	if fallback == "" {
		fallback = append(append([]string{}, o.performers...), o.studios...)[0]
	}
	inputs, err := selectScenes(ctx, srv, o.performers, o.studios, fallback)
	if err != nil {
		return err
	}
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

// selectScenes is the union of every named performer's and studio's
// scenes, in id order.
func selectScenes(ctx context.Context, srv server.Server, performers, studios []string, fallback string) ([]plan.Input, error) {
	byID := map[string]server.Scene{}
	add := func(scenes []server.Scene, err error) error {
		if err != nil {
			return err
		}
		for _, sc := range scenes {
			byID[sc.ID] = sc
		}
		return nil
	}
	for _, name := range performers {
		if err := add(srv.ScenesByPerformer(ctx, name)); err != nil {
			return nil, err
		}
	}
	for _, name := range studios {
		if err := add(srv.ScenesByStudio(ctx, name)); err != nil {
			return nil, err
		}
	}
	out := make([]plan.Input, 0, len(byID))
	for _, sc := range byID {
		out = append(out, plan.Input{Scene: sc, Fallback: fallback})
	}
	sort.Slice(out, func(i, j int) bool {
		a, aerr := strconv.Atoi(out[i].Scene.ID)
		b, berr := strconv.Atoi(out[j].Scene.ID)
		if aerr == nil && berr == nil {
			return a < b
		}
		return out[i].Scene.ID < out[j].Scene.ID
	})
	return out, nil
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
	fmt.Fprintf(w, "%d scenes, %d files, %d to move", scenes, len(p.Rows), moves)
	if len(parts) > 0 {
		fmt.Fprintf(w, "; %s", strings.Join(parts, ", "))
	}
	fmt.Fprintln(w)
}
