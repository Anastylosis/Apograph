package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/pflag"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/doctor"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/steps"
)

const (
	modeMove = "move"
	modeCopy = "copy"
)

// modeFlags are --copy and --move, which override the config's mode for
// one run.
type modeFlags struct{ copy, move bool }

func (m *modeFlags) add(f *pflag.FlagSet) {
	f.BoolVar(&m.copy, "copy", false, "leave the source files in place (overrides mode in the config)")
	f.BoolVar(&m.move, "move", false, "quarantine the source files once verified on the destination (overrides mode in the config)")
}

func (m modeFlags) resolve(cfg *config.Config) (string, error) {
	switch {
	case m.copy && m.move:
		return "", errors.New("--copy and --move do not go together")
	case m.copy:
		return modeCopy, nil
	case m.move:
		return modeMove, nil
	}
	return cfg.Mode, nil
}

// moveReport is what verify and quarantine did, or would do.
type moveReport struct {
	Mode string `json:"mode"`
	// Dir is the quarantine folder of the day, in move mode.
	Dir    string        `json:"quarantine_dir,omitempty"`
	Checks []steps.Check `json:"checks,omitempty"`
	// AfterCopy is how many new files a dry run would verify and
	// quarantine once copied.
	AfterCopy   int                `json:"after_copy,omitempty"`
	Quarantined *steps.Quarantined `json:"quarantined,omitempty"`
}

func (m *moveReport) counts() (verified int, bytes int64, kept []steps.Check) {
	for _, c := range m.Checks {
		if c.Verified() {
			verified++
			bytes += c.Size
		} else {
			kept = append(kept, c)
		}
	}
	return verified, bytes, kept
}

func today() string { return time.Now().Format(steps.DayLayout) }

// planMove is the dry run's view of the move: the files the destination
// already has are checked, all but the checksum; new files are checked once
// copied.
func planMove(ctx context.Context, env *steps.Env, cfg *config.Config, mode string, picked *picked, sel *steps.Selection) (*moveReport, error) {
	m := &moveReport{Mode: mode}
	if mode != modeMove {
		return m, nil
	}
	m.Dir = steps.QuarantineDay(cfg.Quarantine.Dir, today())
	var err error
	if m.Checks, err = steps.Verify(ctx, env, sel.Present, picked.Inputs, false); err != nil {
		return m, err
	}
	kept, err := steps.CheckKept(ctx, env, sel.Same)
	if err != nil {
		return m, err
	}
	m.Checks = append(m.Checks, kept...)
	for _, it := range sel.Items {
		if it.Conflict == "" {
			m.AfterCopy++
		}
	}
	return m, nil
}

// moveRows are the source files to verify after a committed run: the files
// it placed, and in move mode also those the destination already had.
func moveRows(mode string, sel *steps.Selection, placed []*steps.Item) []plan.Row {
	var rows []plan.Row
	if mode == modeMove {
		rows = append(rows, sel.Present...)
	}
	for _, it := range placed {
		rows = append(rows, it.Row)
	}
	return rows
}

// errVerifyCut is a run cut while verifying: nothing had been quarantined.
var errVerifyCut = errors.New("cut off while verifying; nothing was quarantined, and the next run verifies again")

// carryMove verifies the rows with checksums and, in move mode,
// quarantines what passed. A cut or a lost host during the verify gives
// errVerifyCut: everything before it stands, and nothing needs undoing.
func carryMove(ctx context.Context, env *steps.Env, cfg *config.Config, mode string, picked *picked, rows []plan.Row, same []steps.SameScene) (*moveReport, error) {
	m := &moveReport{Mode: mode}
	var err error
	m.Checks, err = steps.Verify(ctx, env, rows, picked.Inputs, true)
	if err == nil && mode == modeMove {
		var kept []steps.Check
		kept, err = steps.CheckKept(ctx, env, same)
		m.Checks = append(m.Checks, kept...)
	}
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, ssh.ErrDown) {
			return nil, fmt.Errorf("%w: %w", errVerifyCut, err)
		}
		return m, err
	}
	if mode != modeMove || len(m.Checks) == 0 {
		return m, nil
	}
	day := today()
	m.Dir = steps.QuarantineDay(cfg.Quarantine.Dir, day)
	q, err := steps.Quarantine(ctx, env, cfg.Quarantine.Dir, day, m.Checks)
	m.Quarantined = &q
	return m, err
}

// printMovePlan lists every file a committed move run would quarantine or
// keep.
func printMovePlan(w io.Writer, m *moveReport) {
	if m == nil || m.Mode != modeMove {
		return
	}
	for _, c := range m.Checks {
		if c.Verified() {
			if c.Instead != "" {
				fmt.Fprintf(w, "quarantine %s\n      the destination keeps another encode of the scene: %s\n      oshash %s\n", c.Src, c.Dst, c.Oshash)
				continue
			}
			fmt.Fprintf(w, "quarantine %s\n      on the destination as %s\n      oshash %s\n", c.Src, c.Dst, c.Oshash)
			for _, sc := range c.Sidecars {
				fmt.Fprintf(w, "      with %s\n", sc)
			}
			continue
		}
		fmt.Fprintf(w, "KEEP       %s\n      %s\n", c.Src, c.Problem)
	}
	n, bytes, kept := m.counts()
	instead := 0
	for _, c := range m.Checks {
		if c.Verified() && c.Instead != "" {
			instead++
		}
	}
	fmt.Fprintf(w, "move: %d files already on the destination would go to %s (%s) once their sha256 matches on both hosts",
		n, m.Dir, doctor.Bytes(bytes))
	if instead > 0 {
		fmt.Fprintf(w, "; %d of them are other encodes, which no sha256 can compare: the kept file is checked instead", instead)
	}
	if len(kept) > 0 {
		fmt.Fprintf(w, ", %d kept", len(kept))
	}
	if m.AfterCopy > 0 {
		fmt.Fprintf(w, "; the %d new files follow once copied and verified", m.AfterCopy)
	}
	fmt.Fprintln(w)
}

// moveLine sums up verify and quarantine in one line.
func moveLine(m *moveReport) string {
	if m == nil || len(m.Checks) == 0 {
		return ""
	}
	n, _, kept := m.counts()
	if m.Quarantined == nil {
		return fmt.Sprintf("verified %d of %d new files on the destination (copy mode: the source keeps them)", n, len(m.Checks))
	}
	s := fmt.Sprintf("verified %d of %d files; quarantined %d (%s) into %s", n, len(m.Checks), m.Quarantined.Files, doctor.Bytes(m.Quarantined.Bytes), m.Dir)
	if len(kept) > 0 {
		s += fmt.Sprintf("; %d kept on the source", len(kept))
	}
	return s
}

func keptLines(m *moveReport) []string {
	if m == nil {
		return nil
	}
	_, _, kept := m.counts()
	out := make([]string, len(kept))
	for i, c := range kept {
		out[i] = c.Src + ": " + c.Problem
	}
	return out
}

func printMoveDone(w io.Writer, m *moveReport) {
	if line := moveLine(m); line != "" {
		fmt.Fprintln(w, line)
	}
	for _, k := range keptLines(m) {
		fmt.Fprintf(w, "kept %s\n", k)
	}
	if m != nil && m.Quarantined != nil && m.Quarantined.Files > 0 {
		fmt.Fprintln(w, "run a clean on the source server, so it forgets the quarantined files")
	}
}
