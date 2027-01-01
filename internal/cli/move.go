package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/steps"
	"github.com/Anastylosis/Apograph/internal/text"
	"github.com/Anastylosis/shared/bytesize"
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
	AfterCopy int `json:"after_copy,omitempty"`
	// Quick is verify.checksum copied or none: files already there get no
	// sha256.
	Quick bool `json:"quick_checks,omitempty"`
	// settled means an undo takes back no more than the quarantining.
	settled     bool
	Quarantined *steps.Quarantined `json:"quarantined,omitempty"`
	// Brought is how many subtitles the destination lacked and now has.
	Brought int `json:"subtitles_brought,omitempty"`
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
	m := &moveReport{Mode: mode, Quick: !cfg.Verify.ChecksumPresent()}
	if mode != modeMove {
		return m, nil
	}
	m.Dir = steps.QuarantineDay(cfg.Quarantine.Dir, today())
	var err error
	coming := make([]*steps.Item, len(sel.Items))
	for i := range sel.Items {
		coming[i] = &sel.Items[i]
	}
	present, twins := steps.ReplacedTwins(sel.Present, coming)
	if m.Checks, err = steps.Verify(ctx, env, present, picked.Inputs, false); err != nil {
		return m, err
	}
	kept, err := steps.CheckKept(ctx, env, slices.Concat(sel.Same, twins))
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

// verifyRows verifies rows with the checksums verify.checksum asks for: the
// rest get their oshash computed again on both disks instead.
func verifyRows(ctx context.Context, env *steps.Env, cfg *config.Config, picked *picked, rows []moveRow) ([]steps.Check, error) {
	var full, quick []plan.Row
	for _, r := range rows {
		checksum := cfg.Verify.ChecksumCopied()
		if r.present {
			checksum = cfg.Verify.ChecksumPresent()
		}
		if checksum {
			full = append(full, r.Row)
		} else {
			quick = append(quick, r.Row)
		}
	}
	checks, err := steps.Verify(ctx, env, full, picked.Inputs, true)
	if err != nil || len(quick) == 0 {
		return checks, err
	}
	more, err := steps.Verify(ctx, env, quick, picked.Inputs, false)
	if err == nil {
		err = steps.ConfirmOshash(ctx, env, more)
	}
	return append(checks, more...), err
}

// moveRow is a source file to verify, and whether the destination had it
// before the run.
type moveRow struct {
	plan.Row
	present bool
}

// moveRows are the source files to verify after a committed run: the files
// it placed, and in move mode also those the destination already had. same
// are the files that go because another encode is kept.
func moveRows(mode string, sel *steps.Selection, placed []*steps.Item) (rows []moveRow, same []steps.SameScene) {
	if mode == modeMove {
		present, twins := steps.ReplacedTwins(sel.Present, placed)
		for _, r := range present {
			rows = append(rows, moveRow{Row: r, present: true})
		}
		same = slices.Concat(sel.Same, twins)
	}
	for _, it := range placed {
		rows = append(rows, moveRow{Row: it.Row})
	}
	return rows, same
}

// errVerifyCut is a run cut while verifying: nothing had been quarantined.
var errVerifyCut = errors.New("cut off while verifying; nothing was quarantined, and the next run verifies again")

// carryMove verifies the rows with checksums and, in move mode,
// quarantines what passed. A cut or a lost host during the verify gives
// errVerifyCut: everything before it stands, and nothing needs undoing.
// With settle, what the run did up to the quarantine stands as well when
// the quarantining is cut.
func carryMove(ctx context.Context, env *steps.Env, cfg *config.Config, mode string, picked *picked, rows []moveRow, same []steps.SameScene, agreed *agreement, settle bool) (*moveReport, error) {
	m := &moveReport{Mode: mode, Quick: !cfg.Verify.ChecksumPresent()}
	var err error
	m.Checks, err = verifyRows(ctx, env, cfg, picked, rows)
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
	if agreed != nil {
		if err := agreed.confirm(ctx, env, m.Checks); err != nil {
			return m, err
		}
	}
	if m.Brought, err = steps.BringSubtitles(ctx, env, m.Checks); err != nil {
		return m, err
	}
	if settle {
		// Every copy is in place and verified: a cut from here on is undone
		// without taking them back out.
		if err := env.Journal.Settle(); err != nil {
			return m, err
		}
		m.settled = true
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
				printLeft(w, c)
				continue
			}
			fmt.Fprintf(w, "quarantine %s\n      on the destination as %s\n      oshash %s\n", c.Src, c.Dst, c.Oshash)
			for _, sc := range c.Sidecars {
				fmt.Fprintf(w, "      with %s\n", sc)
			}
			for _, sc := range c.Bring {
				fmt.Fprintf(w, "      with %s, copied over first\n", sc)
			}
			printLeft(w, c)
			continue
		}
		fmt.Fprintf(w, "KEEP       %s\n      %s\n", c.Src, c.Problem)
	}
	var had, others int
	var bytes int64
	for _, c := range m.Checks {
		switch {
		case !c.Verified():
			continue
		case c.Instead != "":
			others++
		default:
			had++
		}
		bytes += c.Size
	}
	_, _, kept := m.counts()
	check := "their sha256 matches on both hosts"
	if m.Quick {
		check = "their oshash, computed again on both disks, matches (verify.checksum)"
	}
	var parts []string
	if had > 0 || others == 0 {
		parts = append(parts, text.Count(had, "file")+" already on the destination once "+check)
	}
	if others > 0 {
		parts = append(parts, text.Count(others, "file")+" whose scene is kept in another encode once that one has been checked")
	}
	fmt.Fprintf(w, "move: %s would go to %s: %s", bytesize.Format(bytes), m.Dir, strings.Join(parts, ", "))
	if len(kept) > 0 {
		fmt.Fprintf(w, "; kept on the source: %d", len(kept))
	}
	if m.AfterCopy > 0 {
		fmt.Fprintf(w, "; to follow once copied and verified: %s", text.Count(m.AfterCopy, "new file"))
	}
	fmt.Fprintln(w)
}

func printLeft(w io.Writer, c steps.Check) {
	for _, sc := range c.Left {
		fmt.Fprintf(w, "      KEEP %s\n           %s\n", sc, whyLeft(c))
	}
}

// whyLeft says why a subtitle stays though its video goes.
func whyLeft(c steps.Check) string {
	if c.Instead != "" {
		return "its video goes without it: the destination keeps another encode, which may be timed differently"
	}
	return "its video goes without it: the destination has another file by that name, takes no subtitles, or could not be given this one"
}

// moveLine sums up verify and quarantine in one line.
func moveLine(m *moveReport) string {
	if m == nil || len(m.Checks) == 0 {
		return ""
	}
	n, _, kept := m.counts()
	if m.Quarantined == nil {
		return fmt.Sprintf("verified %d of %s on the destination (copy mode: the source keeps them)", n, text.Count(len(m.Checks), "new file"))
	}
	s := fmt.Sprintf("verified %d of %s; quarantined %d (%s) into %s", n, text.Count(len(m.Checks), "file"), m.Quarantined.Files, bytesize.Format(m.Quarantined.Bytes), m.Dir)
	if m.Brought > 0 {
		s += "; brought " + text.Count(m.Brought, "subtitle") + " the destination lacked"
	}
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
	if m.Quarantined == nil {
		return out
	}
	for _, c := range m.Checks {
		if c.Verified() {
			for _, sc := range c.Left {
				out = append(out, sc+": "+whyLeft(c))
			}
		}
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
