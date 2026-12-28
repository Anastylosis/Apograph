package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/steps"
	"github.com/Anastylosis/Apograph/internal/text"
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
			dst, err := dialDestination(ctx, cfg, paths, g.prompter())
			if err != nil {
				return err
			}
			env := &steps.Env{Rules: rules, Durations: durations, Dst: dst, DstPaths: paths, Log: cmd.ErrOrStderr()}
			out := cmd.OutOrStdout()
			if !commit {
				sel, err := selectEntries(ctx, dst, entries, true, env.Log)
				if err != nil {
					return err
				}
				for _, e := range sel.Missing {
					fmt.Fprintf(cmd.ErrOrStderr(), "the destination has no %s\n", e)
				}
				rows, err := planReplan(ctx, cfg, env, sel.Inputs)
				if err != nil {
					return err
				}
				rep := replanReport{Files: len(rows), NotOnDestination: sel.Missing, Renames: []rename{}}
				for _, r := range rows {
					if r.Moves() {
						rep.Renames = append(rep.Renames, rename{From: r.Src, To: r.Dst})
					}
				}
				if g.json {
					return writeJSON(out, rep)
				}
				printRenames(out, rep.Renames)
				if len(rep.Renames) == 0 {
					fmt.Fprintf(out, "%s planned, all already named so\n", text.Count(rep.Files, "file"))
					return nil
				}
				fmt.Fprintf(out, "%d of %s would be renamed\ndry run: --commit renames them\n", len(rep.Renames), text.Count(rep.Files, "file"))
				return nil
			}
			if cfg.Destination.SSH.Host == "" {
				return errors.New("destination.ssh.host is needed to rename files")
			}
			fs, err := dialFS(ctx, cfg.Destination.SSH)
			if err != nil {
				return fmt.Errorf("destination host: %w", err)
			}
			defer func() { _ = fs.Close() }()
			env.DstFS = fs
			if err = openRun(ctx, cmd, cfg, env, "replan "+strings.Join(os.Args[1:], " ")); err != nil {
				return err
			}
			renames, err := replan(ctx, env, entries)
			err = endJournal(ctx, env.Journal, err)
			if g.json {
				return errors.Join(err, writeJSON(out, replanReport{Renames: append([]rename{}, renames...), Committed: true}))
			}
			printRenames(out, renames)
			fmt.Fprintf(out, "renamed %s\n", text.Count(len(renames), "file"))
			return err
		},
	}
	f := cmd.Flags()
	sf.add(f)
	f.BoolVar(&commit, "commit", false, "rename the files")
	return cmd
}

// planReplan is what a committed replan would move. Without the
// destination's host it cannot see how folders are spelled on disk, and
// plans from the metadata alone.
func planReplan(ctx context.Context, cfg *config.Config, env *steps.Env, inputs []plan.Input) ([]plan.Row, error) {
	if cfg.Destination.SSH.Host == "" {
		p, err := plan.Make(ctx, env.Rules, env.DstPaths, inputs, env.Durations)
		if err != nil {
			return nil, err
		}
		return p.Rows, nil
	}
	fs, err := dialFS(ctx, cfg.Destination.SSH)
	if err != nil {
		return nil, fmt.Errorf("destination host: %w", err)
	}
	defer func() { _ = fs.Close() }()
	env.DstFS = fs
	return steps.PlanReplan(ctx, env, inputs)
}

// replanReport is replan's JSON output. Files, the number planned, is known
// to the dry run only.
type replanReport struct {
	Renames          []rename     `json:"renames"`
	Files            int          `json:"files,omitempty"`
	NotOnDestination []list.Entry `json:"not_on_destination,omitempty"`
	Committed        bool         `json:"committed"`
}

func printRenames(w io.Writer, rs []rename) {
	for _, r := range rs {
		fmt.Fprintf(w, "%s\n  -> %s\n", r.From, r.To)
	}
}

type unmatchReport struct {
	Scenes    []unmatched `json:"scenes"`
	Committed bool        `json:"committed"`
}

type unmatched struct {
	ID string `json:"id"`
	// Deleted are the performers, studios and tags left with nothing.
	Deleted []string `json:"deleted,omitempty"`
	Error   string   `json:"error,omitempty"`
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
			rep := unmatchReport{Committed: commit}
			if !commit && g.json {
				for _, id := range args {
					rep.Scenes = append(rep.Scenes, unmatched{ID: id})
				}
				return writeJSON(out, rep)
			}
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
			dst, err := dialServer(cmd.Context(), "destination", cfg.Destination.Server, g.prompter())
			if err != nil {
				return err
			}
			var errs []error
			for _, id := range args {
				removed, err := dst.Unmatch(cmd.Context(), id)
				done := unmatched{ID: id, Deleted: removed}
				if err != nil {
					done.Error = err.Error()
					errs = append(errs, fmt.Errorf("scene %s: %w", id, err))
				}
				rep.Scenes = append(rep.Scenes, done)
				if err != nil || g.json {
					continue
				}
				fmt.Fprintf(out, "cleared scene %s", id)
				if len(removed) > 0 {
					fmt.Fprintf(out, "; deleted %s", strings.Join(removed, ", "))
				}
				fmt.Fprintln(out)
			}
			if g.json {
				return errors.Join(append(errs, writeJSON(out, rep))...)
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
