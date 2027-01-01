package cli

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/meta"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/steps"
)

func newFlattenCmd(g *globals) *cobra.Command {
	var commit bool
	cmd := &cobra.Command{
		Use:   "flatten",
		Short: "Leave only brands as parent studios on the destination",
		Long: "Unlink every studio on the destination from a parent that is not one of layout.brands, " +
			"hang layout.brand_studios under their brand (creating it if needed), and delete the " +
			"former parents left with no children and nothing of their own. Without --commit it " +
			"only lists the changes.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := g.load()
			if err != nil {
				return err
			}
			dst, err := dialServer(cmd.Context(), "destination", cfg.Destination.Server, g.prompter())
			if err != nil {
				return err
			}
			if commit {
				lock, err := journal.Wait(cmd.Context(), cfg.Journal, waiting(cmd))
				if err != nil {
					return err
				}
				defer func() { _ = lock.Close() }()
			}
			f, err := meta.Flatten(cmd.Context(), dst, cfg.Layout.Brands, cfg.Layout.BrandStudios, commit)
			if g.json {
				if jerr := writeJSON(cmd.OutOrStdout(), f); jerr != nil {
					return jerr
				}
				return err
			}
			out := cmd.OutOrStdout()
			if f != nil {
				for _, r := range f.Relinked {
					fmt.Fprintf(out, "%s: parent %s -> %s\n", r.Studio, orNone(r.From), orNone(r.To))
				}
				for _, n := range f.Created {
					fmt.Fprintf(out, "create brand %s\n", n)
				}
				for _, n := range f.Deleted {
					fmt.Fprintf(out, "delete %s (left with nothing)\n", n)
				}
				if f.Empty() {
					fmt.Fprintln(out, "the studios are flat already")
				} else if !commit {
					fmt.Fprintln(out, "dry run: --commit changes the studios")
				}
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&commit, "commit", false, "change the studios")
	return cmd
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func newLinksCmd(g *globals) *cobra.Command {
	var commit, each bool
	cmd := &cobra.Command{
		Use:   "links",
		Short: "Rebuild the destination's per-performer view of hard links",
		Long: "Make extras.links on the destination hold one hard link per performer for every " +
			"named scene: <performer>/<studio>/<date> - <title>[ [code]].<ext>, and one for each " +
			"subtitle beside its video. Links Apograph " +
			"made earlier are re-pointed or removed as the scenes change; other files are never " +
			"touched. Without --commit it only counts; --list names every change.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			cfg, err := g.load()
			if err != nil {
				return err
			}
			if cfg.Extras.Links == "" {
				return errors.New("extras.links is not set")
			}
			rules, err := plan.RulesFrom(cfg.Layout)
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
			if cfg.Destination.SSH.Host == "" {
				return errors.New("destination.ssh.host is needed for the links")
			}
			fs, err := dialFS(ctx, cfg.Destination.SSH)
			if err != nil {
				return fmt.Errorf("destination host: %w", err)
			}
			defer func() { _ = fs.Close() }()
			env := &steps.Env{Rules: rules, Dst: dst, DstFS: fs, DstPaths: paths, Log: cmd.ErrOrStderr()}
			if commit {
				if err = openRun(ctx, cfg, env, "links", false, waiting(cmd)); err != nil {
					return err
				}
			}
			c, err := links(ctx, env, cfg)
			if env.Journal != nil {
				if err = endJournal(ctx, env.Journal, err); ctx.Err() != nil {
					return err
				}
			}
			// Cut short, the counts would pass for the whole view's.
			if c != nil && !keepJournal(ctx, err) {
				if g.json {
					if jerr := writeJSON(cmd.OutOrStdout(), c); jerr != nil {
						return jerr
					}
				} else {
					if each {
						for _, a := range c.Acts {
							fmt.Fprintln(cmd.OutOrStdout(), linkLine(a))
						}
					}
					printExtras(cmd.OutOrStdout(), extrasReport{Links: c})
					for _, n := range c.NotOurs {
						fmt.Fprintf(cmd.OutOrStdout(), "  taken: %s\n", n)
					}
					for _, f := range c.Unreadable {
						fmt.Fprintf(cmd.OutOrStdout(), "  not readable: %s\n", f)
					}
					if len(c.Unreadable) > 0 {
						fmt.Fprintln(cmd.OutOrStdout(), "the server lists files that cannot be read; if they are gone, a clean on the destination server drops them")
					}
					if !commit {
						fmt.Fprintln(cmd.OutOrStdout(), "dry run: --commit changes the links")
					}
				}
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&commit, "commit", false, "change the links")
	cmd.Flags().BoolVar(&each, "list", false, "name every link made, re-pointed or removed (not with --json)")
	return cmd
}

func linkLine(a steps.LinkAct) string {
	if a.Do == steps.LinkRemove {
		return fmt.Sprintf("%-7s %s", a.Do, a.Link)
	}
	return fmt.Sprintf("%-7s %s\n        -> %s", a.Do, a.Link, a.File)
}
