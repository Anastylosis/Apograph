package cli

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/steps"
)

func newReplanCmd(g *globals) *cobra.Command {
	var performers, studios []string
	var fallback string
	var commit bool
	cmd := &cobra.Command{
		Use:   "replan",
		Short: "Rename the destination's files to the names its own metadata gives",
		Long: "Plan the names of the selection's files from the destination's metadata and move " +
			"each file whose name changed, then have the destination scan them. Without --commit " +
			"it only lists the moves.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(performers)+len(studios) == 0 {
				return errors.New("select something with --performer or --studio")
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			cfg, err := g.load()
			if err != nil {
				return err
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
			paths, err := pathmap.New(cfg.Destination.Paths)
			if err != nil {
				return fmt.Errorf("destination.paths: %w", err)
			}
			dst, err := openServer(ctx, "destination", cfg.Destination.Server, g.prompter())
			if err != nil {
				return err
			}
			env := &steps.Env{Rules: rules, Durations: durations, Dst: dst, DstPaths: paths, Log: cmd.ErrOrStderr()}
			out := cmd.OutOrStdout()
			if !commit {
				fb := fallback
				if fb == "" {
					fb = append(append([]string{}, performers...), studios...)[0]
				}
				inputs, err := selectScenes(ctx, dst, performers, studios, fb)
				if err != nil {
					return err
				}
				p, err := plan.Make(ctx, rules, paths, inputs, durations)
				if err != nil {
					return err
				}
				n := 0
				for _, r := range p.Rows {
					if r.Moves() {
						n++
						fmt.Fprintf(out, "%s\n  -> %s\n", r.Src, r.Dst)
					}
				}
				fmt.Fprintf(out, "%d of %d files would be renamed\ndry run: --commit renames them\n", n, len(p.Rows))
				return nil
			}
			if cfg.Destination.SSH.Host == "" {
				return errors.New("destination.ssh.host is needed to rename files")
			}
			fs, err := openFS(ctx, cfg.Destination.SSH)
			if err != nil {
				return fmt.Errorf("destination host: %w", err)
			}
			defer func() { _ = fs.Close() }()
			env.DstFS = fs
			if env.Journal, err = journal.Open(cfg.Journal, "replan "+strings.Join(os.Args[1:], " ")); err != nil {
				return err
			}
			n, err := replan(ctx, env, performers, studios, fallback)
			if ctx.Err() != nil {
				env.Journal.Abandon()
				return fmt.Errorf("%w; cut off, `apograph undo` reverses what it did", ctx.Err())
			}
			if ferr := env.Journal.Finish(); ferr != nil {
				return ferr
			}
			fmt.Fprintf(out, "renamed %d files\n", n)
			return err
		},
	}
	f := cmd.Flags()
	f.StringArrayVar(&performers, "performer", nil, "select a performer's scenes (repeatable)")
	f.StringArrayVar(&studios, "studio", nil, "select a studio's scenes, sub-studios included (repeatable)")
	f.StringVar(&fallback, "fallback", "", "top folder for scenes with no studio (default: the first name selected)")
	f.BoolVar(&commit, "commit", false, "rename the files")
	return cmd
}

func newUnmatchCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "unmatch SCENE_ID...",
		Short: "Clear a wrong match on the destination",
		Long: "Clear the metadata of destination scenes matched to the wrong stash-box scene, and " +
			"delete the performers, studios and tags left with no scene. The files stay; a replan " +
			"moves them to the unidentified folder.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := g.load()
			if err != nil {
				return err
			}
			dst, err := openServer(cmd.Context(), "destination", cfg.Destination.Server, g.prompter())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			var errs []error
			for _, id := range args {
				removed, err := dst.Unmatch(cmd.Context(), id)
				if err != nil {
					errs = append(errs, fmt.Errorf("scene %s: %w", id, err))
					continue
				}
				fmt.Fprintf(out, "cleared scene %s", id)
				if len(removed) > 0 {
					fmt.Fprintf(out, "; deleted %s", strings.Join(removed, ", "))
				}
				fmt.Fprintln(out)
			}
			if len(errs) == 0 {
				fmt.Fprintln(out, "the files keep their names until `apograph replan --commit`")
			}
			return errors.Join(errs...)
		},
	}
}
