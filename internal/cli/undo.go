package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/journal"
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
		fs, err := openFS(ctx, s)
		if err != nil {
			return fmt.Errorf("%s host: %w", e.Side, err)
		}
		defer func() { _ = fs.Close() }()
		sides[e.Side] = fs
	}
	steps, undoErr := journal.Undo(ctx, path, sides, !commit)
	rep := undoReport{Journal: path, Command: h.Command, Commit: commit}
	for _, s := range steps {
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
