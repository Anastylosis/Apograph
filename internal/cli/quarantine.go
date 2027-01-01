package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/steps"
	"github.com/Anastylosis/Apograph/internal/text"
	"github.com/Anastylosis/shared/bytesize"
)

func newQuarantineCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "quarantine",
		Short: "Show the quarantines: files moved off the source, and files replaced on the destination",
		Long: "Show each day's folder in quarantine.dir (source files verified on the destination) " +
			"and quarantine.destination_dir (destination files a better encode replaced), with its " +
			"files and size, and whether it is older than quarantine.days, so `apograph quarantine " +
			"purge` deletes it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := quarantineConfig(g)
			if err != nil {
				return err
			}
			all := []sideDay{}
			out := cmd.OutOrStdout()
			for _, q := range quarantines(cfg) {
				days, err := q.days(cmd.Context(), dialFS, cfg.Quarantine.Days)
				if err != nil {
					return err
				}
				if !g.json {
					printDays(out, q, days)
				}
				for _, d := range days {
					all = append(all, sideDay{Side: q.side, Day: d})
				}
			}
			if g.json {
				return writeJSON(out, all)
			}
			return nil
		},
	}
	cmd.AddCommand(newPurgeCmd(g), newRestoreCmd(g), newReleaseCmd(g))
	return cmd
}

func quarantineConfig(g *globals) (*config.Config, error) {
	cfg, err := g.load()
	if err != nil {
		return nil, err
	}
	if len(quarantines(cfg)) == 0 {
		return nil, errors.New("neither quarantine.dir nor quarantine.destination_dir is set")
	}
	return cfg, nil
}

// quarantine is one side's quarantine folder.
type quarantine struct {
	side string
	dir  string
	ssh  config.SSH
}

// quarantines are the configured ones: the source's holds what was moved,
// the destination's what was replaced.
func quarantines(cfg *config.Config) []quarantine {
	var out []quarantine
	if cfg.Quarantine.Dir != "" {
		out = append(out, quarantine{"source", cfg.Quarantine.Dir, cfg.Source.SSH})
	}
	if cfg.Quarantine.DestinationDir != "" {
		out = append(out, quarantine{"destination", cfg.Quarantine.DestinationDir, cfg.Destination.SSH})
	}
	return out
}

// days lists the quarantine's day folders, over a connection of its own.
func (q quarantine) days(ctx context.Context, dial func(context.Context, config.SSH) (files.FS, error), keep int) ([]steps.Day, error) {
	fs, err := dial(ctx, q.ssh)
	if err != nil {
		return nil, fmt.Errorf("%s host: %w", q.side, err)
	}
	defer func() { _ = fs.Close() }()
	return steps.Days(ctx, fs, q.dir, keep, time.Now())
}

// view turns env to the quarantine's side.
func (q quarantine) view(env *steps.Env) (*steps.Env, error) {
	if q.side == "destination" {
		return env.DestinationQuarantine()
	}
	return env, nil
}

// sideDay is a quarantine day with the side it is on.
type sideDay struct {
	Side string `json:"side"`
	steps.Day
}

func printDays(w io.Writer, q quarantine, days []steps.Day) {
	if len(days) == 0 {
		fmt.Fprintf(w, "%s: %s is empty\n", q.side, q.dir)
		return
	}
	fmt.Fprintf(w, "%s: %s\n", q.side, q.dir)
	for _, d := range days {
		due := ""
		if d.Due {
			due = "  purge deletes it"
		}
		fmt.Fprintf(w, "  %s  %5d files  %10s%s\n", d.Day, d.Files, bytesize.Format(d.Bytes), due)
	}
}

type purgeReport struct {
	Days   []purgeDay         `json:"days"`
	Commit bool               `json:"committed"`
	Purged *steps.Quarantined `json:"purged,omitempty"`
}

type purgeDay struct {
	Side  string         `json:"side"`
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
			"disk and of its size, or the encode that was kept instead of it, or the better encode " +
			"that replaced that copy since (superseded). A file with none of these is kept. " +
			"Deleting cannot be undone. " +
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
				defer func() { _ = lock.Close() }()
				if left, err := journal.Unfinished(cfg.Journal); err != nil || len(left) > 0 {
					return errors.Join(err, fmt.Errorf("%w: undo it before purging", journal.ErrUnfinished))
				}
				// A run of another machine may yet need undoing, which needs
				// what it quarantined.
				if held := markerCheck(ctx, env.DstFS, markerPath(cfg), false); held != "" {
					return fmt.Errorf("not purging while a run is in progress: %s", held)
				}
			}
			if !g.json {
				env.Log = cmd.ErrOrStderr()
			}
			rep := purgeReport{Commit: commit}
			err = purgeAll(ctx, env, cfg, &rep)
			if g.json {
				return errors.Join(writeJSON(cmd.OutOrStdout(), rep), err)
			}
			printPurge(cmd, cfg, rep)
			return err
		},
	}
	cmd.Flags().BoolVar(&commit, "commit", false, "delete the files")
	return cmd
}

// purgeAll checks every quarantine's due days, and then, in a committed
// purge, deletes what passed. The destination's records of replaced files
// are read before anything goes: they lead from a source file to the
// encode that now stands in for its copy.
func purgeAll(ctx context.Context, env *steps.Env, cfg *config.Config, rep *purgeReport) error {
	reps := steps.Replacements{}
	if cfg.Quarantine.DestinationDir != "" {
		view, err := env.DestinationQuarantine()
		if err != nil {
			return err
		}
		if reps, err = steps.ReadReplacements(ctx, view); err != nil {
			return fmt.Errorf("the destination's quarantine: %w", err)
		}
	}
	type planned struct {
		env *steps.Env
		dir string
		at  int
	}
	var todo []planned
	for _, q := range quarantines(cfg) {
		view, err := q.view(env)
		if err != nil {
			return err
		}
		days, err := steps.Days(ctx, view.SrcFS, q.dir, cfg.Quarantine.Days, time.Now())
		if err != nil {
			return err
		}
		for _, d := range days {
			if !d.Due {
				continue
			}
			doomed, err := steps.PlanPurge(ctx, view, d.Path, reps)
			if err != nil {
				return err
			}
			todo = append(todo, planned{view, d.Path, len(rep.Days)})
			rep.Days = append(rep.Days, purgeDay{Side: q.side, Day: d.Day, Files: doomed})
		}
	}
	if !rep.Commit {
		return nil
	}
	rep.Purged = &steps.Quarantined{}
	var errs []error
	for _, t := range todo {
		done, err := steps.Purge(ctx, t.env, t.dir, rep.Days[t.at].Files)
		rep.Purged.Files += done.Files
		rep.Purged.Bytes += done.Bytes
		if err != nil {
			errs = append(errs, err)
			if ctx.Err() != nil {
				break
			}
		}
	}
	return errors.Join(errs...)
}

func printPurge(cmd *cobra.Command, cfg *config.Config, rep purgeReport) {
	out := cmd.OutOrStdout()
	if len(rep.Days) == 0 {
		fmt.Fprintf(out, "nothing in quarantine is older than %s\n", text.Count(cfg.Quarantine.Days, "day"))
		return
	}
	var n, kept int
	var bytes int64
	for _, d := range rep.Days {
		for _, f := range d.Files {
			if steps.IsRecord(f.Path) {
				continue
			}
			if f.Problem != "" {
				kept++
				fmt.Fprintf(out, "KEEP   %s\n       %s\n", f.Path, f.Problem)
				continue
			}
			n++
			bytes += f.Size
			if !rep.Commit {
				fmt.Fprintf(out, "delete %s\n", f.Path)
				if f.SupersededBy != "" {
					fmt.Fprintf(out, "       superseded by %s, which replaced its copy on the destination\n", f.SupersededBy)
				}
			}
		}
	}
	if !rep.Commit {
		fmt.Fprintf(out, "%s (%s) from %s would be deleted, %d kept\ndry run: --commit deletes them\n", text.Count(n, "file"), bytesize.Format(bytes), text.Count(len(rep.Days), "day"), kept)
		return
	}
	fmt.Fprintf(out, "deleted %s (%s), %d kept\n", text.Count(rep.Purged.Files, "file"), bytesize.Format(rep.Purged.Bytes), kept)
}

type restoreReport struct {
	Files   []steps.Restoring `json:"files"`
	Commit  bool              `json:"committed"`
	Scanned []string          `json:"scanned,omitempty"`
}

func newRestoreCmd(g *globals) *cobra.Command {
	var commit, destination bool
	cmd := &cobra.Command{
		Use:   "restore DAY [PATH]",
		Short: "Move quarantined files back where they came from",
		Long: "Move the files of the quarantine day DAY (as `apograph quarantine` shows it) back to " +
			"where they were, and have that side's server scan them. The source's quarantine is " +
			"meant unless --destination is given. PATH, the path the file had on its host, " +
			"restores only that file or folder. A name taken since is skipped. Later runs leave a " +
			"file restored to the source alone, until `apograph quarantine release` names it. Without --commit " +
			"it only shows what it would do.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			cfg, err := quarantineConfig(g)
			if err != nil {
				return err
			}
			if _, err := steps.ParseDay(args[0]); err != nil {
				return err
			}
			q := quarantine{side: "source", dir: cfg.Quarantine.Dir}
			if destination {
				q = quarantine{side: "destination", dir: cfg.Quarantine.DestinationDir}
			}
			if q.dir == "" {
				return fmt.Errorf("the %s has no quarantine folder in the config", q.side)
			}
			dayDir := steps.QuarantineDay(q.dir, args[0])
			from := dayDir
			if len(args) == 2 {
				if !strings.HasPrefix(args[1], "/") {
					return fmt.Errorf("%q: give the file's path on its host", args[1])
				}
				from = steps.QuarantinePath(q.dir, args[0], args[1])
			}
			env, closeAll, err := openEnv(ctx, g, cfg)
			if err != nil {
				return err
			}
			defer closeAll()
			if commit {
				if err = openRun(ctx, cfg, env, "quarantine restore "+strings.Join(args, " "), waiting(cmd)); err != nil {
					return err
				}
			}
			if env, err = q.view(env); err != nil {
				return err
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
				rep.Scanned, err = carryRestore(ctx, env, q.side, dayDir, rs)
			}
			if g.json {
				if werr := writeJSON(cmd.OutOrStdout(), rep); werr != nil {
					return werr
				}
				return err
			}
			printRestore(cmd, q.side, rep)
			return err
		},
	}
	cmd.Flags().BoolVar(&commit, "commit", false, "move the files back")
	cmd.Flags().BoolVar(&destination, "destination", false, "restore from the destination's quarantine, which holds replaced files")
	return cmd
}

func newReleaseCmd(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "release [PATH...]",
		Short: "Let runs take restored files again",
		Long: "Runs leave a file restored to the source alone. Without PATH, list those files. " +
			"With one, the path the file went back to or a folder above it, runs treat it as any " +
			"other file again: the next one in move mode quarantines it.",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			cfg, err := quarantineConfig(g)
			if err != nil {
				return err
			}
			fs, err := dialFS(ctx, cfg.Source.SSH)
			if err != nil {
				return fmt.Errorf("source host: %w", err)
			}
			defer func() { _ = fs.Close() }()
			all, err := steps.RestoredFiles(ctx, fs, cfg.Quarantine.Dir)
			if err != nil {
				return err
			}
			for _, a := range args {
				if !slices.ContainsFunc(all, func(f steps.RestoredFile) bool { return underPath(f.Path, a) }) {
					return fmt.Errorf("%s: no restored file has this path", a)
				}
			}
			released := []steps.RestoredFile{}
			for _, f := range all {
				if slices.ContainsFunc(args, func(a string) bool { return underPath(f.Path, a) }) {
					if err := steps.Release(ctx, fs, cfg.Quarantine.Dir, f.Oshash); err != nil {
						return err
					}
					released = append(released, f)
				}
			}
			out := cmd.OutOrStdout()
			if len(args) > 0 {
				all = released
			}
			if g.json {
				return writeJSON(out, all)
			}
			for _, f := range all {
				fmt.Fprintln(out, f.Path)
			}
			if len(args) > 0 {
				fmt.Fprintf(out, "%s released: the next move run may quarantine them\n", text.Count(len(all), "file"))
			} else {
				fmt.Fprintf(out, "%s restored; runs leave them alone\n", text.Count(len(all), "file"))
			}
			return nil
		},
	}
}

// underPath says whether p is at dir or below it.
func underPath(p, dir string) bool {
	dir = path.Clean(dir)
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// carryRestore moves rs back, ends the journal, and has the side's server
// scan the folders they went to, which it returns. env is the side's view.
func carryRestore(ctx context.Context, env *steps.Env, side, dayDir string, rs []steps.Restoring) (scanned []string, err error) {
	dirs, err := steps.Restore(ctx, env, dayDir, rs)
	if err = endJournal(ctx, env.Journal, err); keepJournal(ctx, err) {
		return nil, err
	}
	for _, d := range dirs {
		scanned = append(scanned, env.SrcPaths.ToServer(d))
	}
	if serr := env.Src.Scan(ctx, scanned); serr != nil {
		return scanned, errors.Join(err, fmt.Errorf("%s scan: %w", side, serr))
	}
	if side == "destination" {
		err = errors.Join(err, steps.Reattach(ctx, env, rs))
	}
	return scanned, err
}

func printRestore(cmd *cobra.Command, side string, rep restoreReport) {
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
		fmt.Fprintf(out, "%s would go back\ndry run: --commit moves them\n", text.Count(n, "file"))
		return
	}
	fmt.Fprintf(out, "%s back on the %s; scanned %s\n", text.Count(n, "file"), side, text.Count(len(rep.Scanned), "folder"))
}
