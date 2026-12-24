package cli

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/doctor"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/steps"
)

func newQuarantineCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "quarantine",
		Short: "Show the quarantine: source files moved aside once verified on the destination",
		Long: "Show each day's folder in quarantine.dir, its files and size, and whether it is older " +
			"than quarantine.days, so `apograph quarantine purge` deletes it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := quarantineConfig(g)
			if err != nil {
				return err
			}
			fs, err := openFS(cmd.Context(), cfg.Source.SSH)
			if err != nil {
				return fmt.Errorf("source host: %w", err)
			}
			defer func() { _ = fs.Close() }()
			days, err := steps.Days(cmd.Context(), fs, cfg.Quarantine.Dir, cfg.Quarantine.Days, time.Now())
			if err != nil {
				return err
			}
			if g.json {
				return writeJSON(cmd.OutOrStdout(), days)
			}
			out := cmd.OutOrStdout()
			if len(days) == 0 {
				fmt.Fprintf(out, "%s is empty\n", cfg.Quarantine.Dir)
			}
			for _, d := range days {
				due := ""
				if d.Due {
					due = "  purge deletes it"
				}
				fmt.Fprintf(out, "%s  %5d files  %10s%s\n", d.Day, d.Files, doctor.Bytes(d.Bytes), due)
			}
			return nil
		},
	}
	cmd.AddCommand(newPurgeCmd(g), newRestoreCmd(g))
	return cmd
}

func quarantineConfig(g *globals) (*config.Config, error) {
	cfg, err := g.load()
	if err != nil {
		return nil, err
	}
	if cfg.Quarantine.Dir == "" {
		return nil, errors.New("quarantine.dir is not set")
	}
	return cfg, nil
}

type purgeReport struct {
	Days   []purgeDay         `json:"days"`
	Commit bool               `json:"committed"`
	Purged *steps.Quarantined `json:"purged,omitempty"`
}

type purgeDay struct {
	Day   string         `json:"day"`
	Files []steps.Doomed `json:"files"`
}

func newPurgeCmd(g *globals) *cobra.Command {
	var commit bool
	cmd := &cobra.Command{
		Use:   "purge",
		Short: "Delete the quarantine's days older than quarantine.days",
		Long: "Delete the files of each quarantine day older than quarantine.days. Each file is " +
			"checked again first: the destination must still have a file with its oshash, on " +
			"disk and of its size; one whose copy has gone is kept. Deleting cannot be undone. " +
			"Without --commit it only shows what it would delete.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			cfg, err := quarantineConfig(g)
			if err != nil {
				return err
			}
			env, closeAll, err := openEnv(ctx, g, cfg)
			if err != nil {
				return err
			}
			defer closeAll()
			if commit {
				lock, err := journal.Wait(ctx, cfg.Journal, waiting(cmd))
				if err != nil {
					return err
				}
				defer journal.Unlock(lock)
				if left, err := journal.Unfinished(cfg.Journal); err != nil || len(left) > 0 {
					return errors.Join(err, fmt.Errorf("%w: undo it before purging", journal.ErrUnfinished))
				}
				// A run of another machine may yet need undoing, which needs
				// what it quarantined.
				if held := markerCheck(ctx, env.DstFS, markerPath(cfg)); held != "" {
					return fmt.Errorf("not purging while a run is in progress: %s", held)
				}
			}
			days, err := steps.Days(ctx, env.SrcFS, cfg.Quarantine.Dir, cfg.Quarantine.Days, time.Now())
			if err != nil {
				return err
			}
			rep := purgeReport{Commit: commit}
			var errs []error
			for _, d := range days {
				if !d.Due {
					continue
				}
				doomed, err := steps.PlanPurge(ctx, env, d.Path)
				if err != nil {
					return err
				}
				rep.Days = append(rep.Days, purgeDay{Day: d.Day, Files: doomed})
				if !commit {
					continue
				}
				if rep.Purged == nil {
					rep.Purged = &steps.Quarantined{}
				}
				q, err := steps.Purge(ctx, env, d.Path, doomed)
				rep.Purged.Files += q.Files
				rep.Purged.Bytes += q.Bytes
				if err != nil {
					errs = append(errs, err)
					if ctx.Err() != nil {
						break
					}
				}
			}
			if g.json {
				if err := writeJSON(cmd.OutOrStdout(), rep); err != nil {
					return err
				}
				return errors.Join(errs...)
			}
			printPurge(cmd, cfg, rep)
			return errors.Join(errs...)
		},
	}
	cmd.Flags().BoolVar(&commit, "commit", false, "delete the files")
	return cmd
}

func printPurge(cmd *cobra.Command, cfg *config.Config, rep purgeReport) {
	out := cmd.OutOrStdout()
	if len(rep.Days) == 0 {
		fmt.Fprintf(out, "nothing in %s is older than %d days\n", cfg.Quarantine.Dir, cfg.Quarantine.Days)
		return
	}
	var n, kept int
	var bytes int64
	for _, d := range rep.Days {
		for _, f := range d.Files {
			if f.Problem != "" {
				kept++
				fmt.Fprintf(out, "KEEP   %s\n       %s\n", f.Path, f.Problem)
				continue
			}
			n++
			bytes += f.Size
			if !rep.Commit {
				fmt.Fprintf(out, "delete %s\n", f.Path)
			}
		}
	}
	if !rep.Commit {
		fmt.Fprintf(out, "%d files (%s) from %d days would be deleted, %d kept\ndry run: --commit deletes them\n", n, doctor.Bytes(bytes), len(rep.Days), kept)
		return
	}
	fmt.Fprintf(out, "deleted %d files (%s), %d kept\n", rep.Purged.Files, doctor.Bytes(rep.Purged.Bytes), kept)
}

type restoreReport struct {
	Files   []steps.Restoring `json:"files"`
	Commit  bool              `json:"committed"`
	Scanned []string          `json:"scanned,omitempty"`
}

func newRestoreCmd(g *globals) *cobra.Command {
	var commit bool
	cmd := &cobra.Command{
		Use:   "restore DAY [PATH]",
		Short: "Move quarantined files back where they came from",
		Long: "Move the files of the quarantine day DAY (as `apograph quarantine` shows it) back to " +
			"where they were on the source, and have the source server scan them. PATH, a source " +
			"host path, restores only that file or folder. A name taken since is skipped. Without " +
			"--commit it only shows what it would do.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			cfg, err := quarantineConfig(g)
			if err != nil {
				return err
			}
			if _, err := time.Parse(steps.DayLayout, args[0]); err != nil {
				return fmt.Errorf("%q is not a day like 2026-12-20", args[0])
			}
			dayDir := steps.QuarantineDay(cfg.Quarantine.Dir, args[0])
			from := dayDir
			if len(args) == 2 {
				if !strings.HasPrefix(args[1], "/") {
					return fmt.Errorf("%q: give the file's path on the source host", args[1])
				}
				from = steps.QuarantinePath(cfg.Quarantine.Dir, args[0], args[1])
			}
			env, closeAll, err := openEnv(ctx, g, cfg)
			if err != nil {
				return err
			}
			defer closeAll()
			if commit {
				if err = openRun(ctx, cmd, cfg, env, "quarantine restore "+strings.Join(args, " ")); err != nil {
					return err
				}
			}
			rs, err := steps.PlanRestore(ctx, env.SrcFS, dayDir, from)
			if err != nil {
				if env.Journal != nil {
					_ = env.Journal.Finish()
				}
				return err
			}
			rep := restoreReport{Files: rs, Commit: commit}
			if commit {
				var dirs []string
				dirs, err = steps.Restore(ctx, env, dayDir, rs)
				if err = endJournal(ctx, env.Journal, err); err == nil || !keepJournal(ctx, err) {
					for _, d := range dirs {
						rep.Scanned = append(rep.Scanned, env.SrcPaths.ToServer(d))
					}
					if serr := env.Src.Scan(ctx, rep.Scanned); serr != nil {
						err = errors.Join(err, fmt.Errorf("source scan: %w", serr))
					}
				}
			}
			if g.json {
				if werr := writeJSON(cmd.OutOrStdout(), rep); werr != nil {
					return werr
				}
				return err
			}
			printRestore(cmd, rep)
			return err
		},
	}
	cmd.Flags().BoolVar(&commit, "commit", false, "move the files back")
	return cmd
}

func printRestore(cmd *cobra.Command, rep restoreReport) {
	out := cmd.OutOrStdout()
	n := 0
	for _, r := range rep.Files {
		if r.Problem != "" {
			fmt.Fprintf(out, "SKIP    %s\n        %s\n", r.To, r.Problem)
			continue
		}
		n++
		if !rep.Commit {
			fmt.Fprintf(out, "restore %s\n", r.To)
		}
	}
	if !rep.Commit {
		fmt.Fprintf(out, "%d files would go back\ndry run: --commit moves them\n", n)
		return
	}
	fmt.Fprintf(out, "%d files back on the source; scanned %d folders\n", n, len(rep.Scanned))
}
