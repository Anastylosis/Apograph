package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/steps"
)

type undoReport struct {
	Journal string       `json:"journal"`
	Command string       `json:"command"`
	Commit  bool         `json:"commit"`
	Steps   []undoStepJS `json:"steps"`

	started time.Time
	// unscanned is why the destination server was not told of the files that
	// came back.
	unscanned error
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
			defer func() { _ = lock.Close() }()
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
				u := undoing{
					cfg:  cfg,
					host: func(ctx context.Context, _ string, s config.SSH) (files.FS, error) { return dialFS(ctx, s) },
					server: func(ctx context.Context) (server.Server, error) {
						return dialServer(ctx, "destination", cfg.Destination.Server, g.prompter())
					},
				}
				rep, err := u.undo(cmd.Context(), left[i], commit)
				if rep.unscanned != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "scan the destination library before the next run, so its server sees the files that came back: %v\n", rep.unscanned)
				}
				if rep.Journal != "" {
					err = errors.Join(printUndo(cmd.OutOrStdout(), g, rep, err), err)
				}
				if err != nil {
					errs = append(errs, err)
				}
			}
			return errors.Join(errs...)
		},
	}
	cmd.Flags().BoolVar(&commit, "commit", false, "carry the reversal out")
	return cmd
}

// undoing reverses the journals of runs that did not finish.
type undoing struct {
	cfg    *config.Config
	host   func(ctx context.Context, side string, s config.SSH) (files.FS, error)
	server func(context.Context) (server.Server, error)
}

// undo reverses the journal at path, or with commit unset says how it
// would. The report is empty when it did not get as far as the files.
func (u undoing) undo(ctx context.Context, path string, commit bool) (undoReport, error) {
	h, entries, err := journal.Read(path)
	if err != nil {
		return undoReport{}, err
	}
	sides := map[string]files.FS{}
	for _, e := range entries {
		if _, ok := sides[e.Side]; ok {
			continue
		}
		var s config.SSH
		switch e.Side {
		case "source":
			s = u.cfg.Source.SSH
		case "destination":
			s = u.cfg.Destination.SSH
		default:
			return undoReport{}, fmt.Errorf("%s: unknown side %q", path, e.Side)
		}
		fs, err := u.host(ctx, e.Side, s)
		if err != nil {
			return undoReport{}, fmt.Errorf("%s host: %w", e.Side, err)
		}
		defer func() { _ = fs.Close() }()
		sides[e.Side] = fs
	}
	reversed, undoErr := journal.Undo(ctx, path, sides, !commit)
	rep := undoReport{Journal: path, Command: h.Command, Commit: commit, started: h.Started}
	if commit && undoErr == nil {
		if u.cfg.Destination.Staging != "" {
			// The run is reversed: other machines may run again.
			if fs, ok := sides["destination"]; ok {
				releaseRun(fs, markerPath(u.cfg), path)
			} else if fs, err := u.host(ctx, "destination", u.cfg.Destination.SSH); err == nil {
				releaseRun(fs, markerPath(u.cfg), path)
				_ = fs.Close()
			}
		}
		rep.unscanned = u.rescanReturned(ctx, sides["destination"], entries)
	}
	for _, s := range reversed {
		js := undoStepJS{Op: s.Entry.Op, Side: s.Entry.Side, From: s.Entry.From, To: s.Entry.To, Action: s.Action}
		if s.Err != nil {
			js.Error = s.Err.Error()
		}
		rep.Steps = append(rep.Steps, js)
	}
	return rep, undoErr
}

func printUndo(out io.Writer, g *globals, rep undoReport, undoErr error) error {
	if g.json {
		return writeJSON(out, rep)
	}
	fmt.Fprintf(out, "%s (%s, started %s)\n", rep.Journal, rep.Command, rep.started.Local().Format("2006-01-02 15:04"))
	for _, s := range rep.Steps {
		if s.Error != "" {
			fmt.Fprintf(out, "  FAIL %s %s %s: %s\n", s.Side, s.Op, s.To, s.Error)
			continue
		}
		fmt.Fprintf(out, "  %s %s %s: %s\n", s.Side, s.Op, s.To, s.Action)
	}
	if !rep.Commit && undoErr == nil {
		fmt.Fprintln(out, "dry run: --commit reverses it")
	}
	return nil
}

// rescanReturned has the destination scan the library folders files came
// back to: its server may know them, or other files, under other names.
func (u undoing) rescanReturned(ctx context.Context, fs files.FS, entries []journal.Entry) error {
	if fs == nil {
		return nil
	}
	cfg := u.cfg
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
		if _, err := fs.Stat(ctx, e.From); err == nil {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	dst, err := u.server(ctx)
	if err != nil {
		return err
	}
	return dst.Scan(ctx, dirs)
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
