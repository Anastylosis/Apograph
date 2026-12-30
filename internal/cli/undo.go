package cli

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/steps"
)

type undoReport struct {
	Journal string       `json:"journal"`
	Command string       `json:"command"`
	Commit  bool         `json:"commit"`
	Steps   []undoStepJS `json:"steps"`
}

type undoStepJS struct {
	Op     journal.Op `json:"op"`
	Side   string     `json:"side"`
	From   string     `json:"from,omitempty"`
	To     string     `json:"to"`
	Action string     `json:"action,omitempty"`
	Error  string     `json:"error,omitempty"`
}

func newUndoCmd(g *globals) *cobra.Command {
	var commit bool
	cmd := &cobra.Command{
		Use:   "undo",
		Short: "Reverse the file operations of a run that did not finish",
		Long: "Reverse the file operations of a run that did not finish, newest first, " +
			"and delete its journal. Without --commit it only shows what it would do.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := g.load()
			if err != nil {
				return err
			}
			lock, err := journal.Lock(cfg.Journal)
			if err != nil {
				return err
			}
			defer journal.Unlock(lock)
			left, err := journal.Unfinished(cfg.Journal)
			if err != nil {
				return err
			}
			if len(left) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "nothing to undo")
				return nil
			}
			var errs []error
			for i := len(left) - 1; i >= 0; i-- {
				if err := undoOne(cmd, g, cfg, left[i], commit); err != nil {
					errs = append(errs, err)
				}
			}
			return errors.Join(errs...)
		},
	}
	cmd.Flags().BoolVar(&commit, "commit", false, "carry the reversal out")
	return cmd
}

func undoOne(cmd *cobra.Command, g *globals, cfg *config.Config, path string, commit bool) error {
	ctx := cmd.Context()
	h, entries, err := journal.Read(path)
	if err != nil {
		return err
	}
	sides := map[string]files.FS{}
	for _, e := range entries {
		if _, ok := sides[e.Side]; ok {
			continue
		}
		var s config.SSH
		switch e.Side {
		case "source":
			s = cfg.Source.SSH
		case "destination":
			s = cfg.Destination.SSH
		default:
			return fmt.Errorf("%s: unknown side %q", path, e.Side)
		}
		fs, err := dialFS(ctx, s)
		if err != nil {
			return fmt.Errorf("%s host: %w", e.Side, err)
		}
		defer func() { _ = fs.Close() }()
		sides[e.Side] = fs
	}
	reversed, undoErr := journal.Undo(ctx, path, sides, !commit)
	if commit && undoErr == nil && cfg.Destination.Staging != "" {
		// The run is reversed: other machines may run again.
		if fs, ok := sides["destination"]; ok {
			releaseRun(fs, markerPath(cfg), path)
		} else if fs, err := dialFS(ctx, cfg.Destination.SSH); err == nil {
			releaseRun(fs, markerPath(cfg), path)
			_ = fs.Close()
		}
	}
	if commit && undoErr == nil {
		if err := rescanReturned(cmd, g, cfg, sides["destination"], entries); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "scan the destination library before the next run, so its server sees the files that came back: %v\n", err)
		}
	}
	rep := undoReport{Journal: path, Command: h.Command, Commit: commit}
	for _, s := range reversed {
		js := undoStepJS{Op: s.Entry.Op, Side: s.Entry.Side, From: s.Entry.From, To: s.Entry.To, Action: s.Action}
		if s.Err != nil {
			js.Error = s.Err.Error()
		}
		rep.Steps = append(rep.Steps, js)
	}
	if g.json {
		if err := writeJSON(cmd.OutOrStdout(), rep); err != nil {
			return err
		}
		return undoErr
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "%s (%s, started %s)\n", path, h.Command, h.Started.Local().Format("2006-01-02 15:04"))
	for _, s := range rep.Steps {
		if s.Error != "" {
			fmt.Fprintf(out, "  FAIL %s %s %s: %s\n", s.Side, s.Op, s.To, s.Error)
			continue
		}
		fmt.Fprintf(out, "  %s %s %s: %s\n", s.Side, s.Op, s.To, s.Action)
	}
	if !commit && undoErr == nil {
		fmt.Fprintln(out, "dry run: --commit reverses it")
	}
	return undoErr
}

// rescanReturned has the destination scan the library folders files came
// back to: its server may know them, or other files, under other names.
func rescanReturned(cmd *cobra.Command, g *globals, cfg *config.Config, fs files.FS, entries []journal.Entry) error {
	if fs == nil {
		return nil
	}
	paths, err := pathmap.New(cfg.Destination.Paths)
	if err != nil {
		return err
	}
	staging := strings.TrimSuffix(cfg.Destination.Staging, "/") + "/"
	var dirs []string
	for _, e := range entries {
		d := paths.ToServer(path.Dir(e.From))
		if e.Op != journal.OpMove || e.Side != "destination" || strings.HasPrefix(e.From, staging) || slices.Contains(dirs, d) {
			continue
		}
		// A name in the middle of a chain of moves is empty again.
		if _, err := fs.Stat(cmd.Context(), e.From); err == nil {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	dst, err := dialServer(cmd.Context(), "destination", cfg.Destination.Server, g.prompter())
	if err != nil {
		return err
	}
	return dst.Scan(cmd.Context(), dirs)
}

// endJournal finishes the journal of a command that changed files, or
// keeps it for undo when the command was cut off, lost a host, or left a
// move half done. It returns err, explained when the journal is kept.
func endJournal(ctx context.Context, j *journal.Journal, err error) error {
	if !keepJournal(ctx, err) {
		if ferr := j.Finish(); ferr != nil {
			return errors.Join(err, ferr)
		}
		return err
	}
	if j.Empty() {
		// Cut while copying, say: staging is Apograph's own, and an undo
		// would have nothing to do.
		return errors.Join(fmt.Errorf("%w; cut off before any library file was moved: nothing to undo, and the next run carries on from there", errors.Join(ctx.Err(), err)), j.Finish())
	}
	switch {
	case ctx.Err() != nil || errors.Is(err, ssh.ErrDown):
		j.Abandon()
		return fmt.Errorf("%w; cut off, `apograph undo` reverses what it did", errors.Join(ctx.Err(), err))
	case errors.Is(err, steps.ErrUndoNeeded):
		j.Abandon()
		return fmt.Errorf("%w; `apograph undo` reverses the run", err)
	case errors.Is(err, files.ErrHalfDone):
		j.Abandon()
		return fmt.Errorf("%w; a file was left under two names, `apograph undo` reverses the run", err)
	}
	return err
}

// keepJournal says whether a command's journal must stay for undo.
func keepJournal(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, ssh.ErrDown) || errors.Is(err, files.ErrHalfDone) || errors.Is(err, steps.ErrUndoNeeded)
}
