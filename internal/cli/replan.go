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
	var sf selFlags
	var commit bool
	cmd := &cobra.Command{
		Use:   "replan",
		Short: "Rename the destination's files to the names its own metadata gives",
		Long: "Plan the names of the selection's files from the destination's metadata and move " +
			"each file whose name changed, then have the destination scan them. Without --performer " +
			"and --studio it renames the whole list's files. Without --commit it only lists the moves.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			cfg, err := g.load()
			if err != nil {
				return err
			}
			entries, _, err := sf.entriesOrList(cfg)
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
				sel, err := selectEntries(ctx, dst, entries, true)
				if err != nil {
					return err
				}
				for _, e := range sel.Missing {
					fmt.Fprintf(cmd.ErrOrStderr(), "the destination has no %s\n", e)
				}
				p, err := plan.Make(ctx, rules, paths, sel.Inputs, durations)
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
			if err = openRun(ctx, cmd, cfg, env, "replan "+strings.Join(os.Args[1:], " ")); err != nil {
				return err
			}
			renames, err := replan(ctx, env, entries)
			for _, r := range renames {
				fmt.Fprintf(out, "%s\n  -> %s\n", r.From, r.To)
			}
			fmt.Fprintf(out, "renamed %d files\n", len(renames))
			return endJournal(ctx, env.Journal, err)
		},
	}
	f := cmd.Flags()
	sf.add(f)
	f.BoolVar(&commit, "commit", false, "rename the files")
	return cmd
}

func newUnmatchCmd(g *globals) *cobra.Command {
	var commit bool
	cmd := &cobra.Command{
		Use:   "unmatch SCENE_ID...",
		Short: "Clear a wrong match on the destination",
		Long: "Clear the metadata of destination scenes matched to the wrong stash-box scene, and " +
			"delete the performers, studios and tags left with nothing (no scene, image, gallery " +
			"or group). The files keep their folders and names, after a replan too. Without " +
			"--commit it only says what it would clear.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := g.load()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if !commit {
				for _, id := range args {
					fmt.Fprintf(out, "would clear scene %s\n", id)
				}
				fmt.Fprintln(out, "and delete its performers, studios and tags that are left with nothing")
				fmt.Fprintln(out, "dry run: --commit clears them")
				return nil
			}
			// Not during a run: it would change scenes the run is working on.
			lock, err := journal.Wait(cmd.Context(), cfg.Journal, waiting(cmd))
			if err != nil {
				return err
			}
			defer journal.Unlock(lock)
			dst, err := openServer(cmd.Context(), "destination", cfg.Destination.Server, g.prompter())
			if err != nil {
				return err
			}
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
				fmt.Fprintln(out, "the files keep their folders and names; give a scene the right metadata and replan to move its file")
			}
			return errors.Join(errs...)
		},
	}
	cmd.Flags().BoolVar(&commit, "commit", false, "clear the scenes")
	return cmd
}
