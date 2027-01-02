package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/meta"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/steps"
	"github.com/Anastylosis/Apograph/internal/storage"
	"github.com/Anastylosis/Apograph/internal/text"
	"github.com/Anastylosis/shared/bytesize"
)

type runOpts struct {
	selFlags
	modeFlags
	commit     bool
	noIdentify bool
	noGenerate bool
	noList     bool
	exclude    []string
}

func newRunCmd(g *globals) *cobra.Command {
	o := &runOpts{}
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Bring a performer's or studio's files over to the destination",
		Long: "Select the scenes of --performer and --studio on the source, keep the files the " +
			"destination does not have (by oshash), copy them into destination.staging, move " +
			"each to its planned name, and have the destination scan them. A committed run adds " +
			"the names to the list, so `apograph sync` keeps them up to date. Without --commit " +
			"it only shows what it would do.\n\n" +
			"The new files then get their metadata and final names, and each is verified against " +
			"its original. In move mode, the default, the verified originals move to " +
			"quarantine.dir, those of files the destination already had included; --copy leaves " +
			"them in place.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if o.empty() {
				return errors.New("select something with --performer, --studio or --entry (`apograph sync` does the whole list)")
			}
			cfg, err := g.load()
			if err != nil {
				return err
			}
			entries, err := o.selected(cfg)
			if err != nil {
				return err
			}
			return bringOver(cmd, g, bringOpts{
				command: "run", entries: entries, commit: o.commit, noIdentify: o.noIdentify, noGenerate: o.noGenerate, track: !o.noList,
				modes: o.modeFlags, exclude: o.exclude,
			})
		},
	}
	f := cmd.Flags()
	o.selFlags.add(f)
	o.addEntry(f)
	o.modeFlags.add(f)
	f.BoolVar(&o.commit, "commit", false, "carry the run out")
	f.BoolVar(&o.noIdentify, "no-identify", false, "do not run Identify on the destination")
	f.BoolVar(&o.noGenerate, "no-generate", false, "do not have the destination generate previews and the like")
	addExclude(f, &o.exclude)
	f.BoolVar(&o.noList, "no-list", false, "do not add the names to the list")
	return cmd
}

func addExclude(f *pflag.FlagSet, to *[]string) {
	f.StringArrayVar(to, "exclude-file", nil, "leave this source file alone: its path or oshash (repeatable; exclude_files in the config does it for every run)")
}

// bringOpts is what run and sync differ in.
type bringOpts struct {
	command    string
	entries    []list.Entry
	commit     bool
	noIdentify bool
	noGenerate bool
	// sync tolerates names the source does not know and reports per entry.
	sync bool
	// track adds the entries to the list after a committed run.
	track bool
	modes modeFlags
	// exclude are source files to leave alone, by path or oshash.
	exclude []string
	// agreed, when set, is the preview the run carries out: nothing that is
	// not in it is touched, and the steps that go over the whole destination
	// library are left out.
	agreed *agreement
}

type runReport struct {
	Scenes   int          `json:"scenes"`
	Present  int          `json:"already_on_destination"`
	Items    []steps.Item `json:"items"`
	Bytes    int64        `json:"bytes_to_copy"`
	Free     int64        `json:"staging_free"`
	Entries  []entryCount `json:"entries,omitempty"`
	Excluded []string     `json:"excluded,omitempty"`
	// Restored are files brought back from the quarantine, left alone.
	Restored []string          `json:"restored,omitempty"`
	Same     []steps.SameScene `json:"same_scene,omitempty"`
	// Renamed are files the destination server knows by an older name.
	Stale []steps.Renamed `json:"renamed_on_destination,omitempty"`
	// Held are files whose only destination copy config.ignore leaves out.
	Held []steps.Held `json:"held_on_destination,omitempty"`
	// Verify is how much a committed run reads on each host for the
	// checksums; Busy is maintenance already keeping their disks busy.
	Verify    int64    `json:"bytes_to_verify,omitempty"`
	Busy      []string `json:"storage_busy,omitempty"`
	Committed bool     `json:"committed"`
	// Replaced is one line per destination file a better encode replaced.
	Replaced []string `json:"replaced,omitempty"`
	// adopted are the scenes that got a replacing file.
	adopted []string
	// touched are the entries that got new files.
	touched []list.Entry
	placed  []*steps.Item
	// Waiting are files of earlier runs whose metadata is still to come.
	Waiting []meta.Pending   `json:"metadata_waiting,omitempty"`
	Placed  int              `json:"placed"`
	Meta    *meta.Result     `json:"metadata,omitempty"`
	Renamed int              `json:"renamed"`
	Renames []rename         `json:"renames,omitempty"`
	Photos  *steps.PhotoPlan `json:"photo_sets,omitempty"`
	Extras  extrasReport     `json:"extras"`
	Move    *moveReport      `json:"move,omitempty"`
	Report  string           `json:"report,omitempty"`
	Listed  []list.Entry     `json:"added_to_list,omitempty"`
	Errors  []string         `json:"errors,omitempty"`
}

// finishing runs what follows the copy: the metadata and the extras for
// the placed files, then the photo sets and the links. It stops at a cut.
func finishing(ctx context.Context, env *steps.Env, cfg *config.Config, o bringOpts, picked *picked, placed []*steps.Item, rep *runReport, cut func() bool) error {
	var errs []error
	if len(placed)+len(rep.Waiting) > 0 && !cut() {
		errs = append(errs, afterPlacing(ctx, env, cfg, o, picked, placed, rep))
	}
	if !cut() {
		errs = append(errs, photos(ctx, env, rep.Photos, rep))
	}
	if cfg.Extras.Links != "" && o.agreed == nil && !cut() && rep.Placed+rep.Renamed > 0 {
		var err error
		rep.Extras.Links, err = links(ctx, env, cfg)
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// selectRun picks the entries' scenes on the source and the files of them
// the destination lacks.
func selectRun(ctx context.Context, env *steps.Env, o bringOpts) (*picked, *steps.Selection, runReport, error) {
	picked, err := selectEntries(ctx, env.Src, o.entries, o.sync, env.Log)
	if err != nil {
		return nil, nil, runReport{}, err
	}
	env.Exclude = append(slices.Clone(env.Exclude), o.exclude...)
	sel, err := steps.Select(ctx, env, picked.Inputs)
	if err != nil {
		return nil, nil, runReport{}, err
	}
	for _, x := range o.exclude {
		// Mistyped, it would bring over, and quarantine, the very file it
		// was meant to spare.
		if slices.Contains(sel.Unmatched, x) {
			return nil, nil, runReport{}, fmt.Errorf("--exclude-file %s: no selected file has this path or oshash", x)
		}
	}
	rep := runReport{Scenes: sel.Scenes, Present: len(sel.Present), Items: sel.Items, Bytes: sel.Bytes(), Excluded: sel.Excluded, Restored: sel.Restored, Same: sel.Same, Stale: sel.Renamed, Held: sel.Held}
	if o.sync {
		rep.Entries = countEntries(o.entries, picked, sel)
	}
	if rep.Waiting, err = env.Waiting.Read(); err != nil {
		return nil, nil, runReport{}, err
	}
	if rep.Free, err = env.DstFS.FreeSpace(ctx, env.Staging); err != nil {
		rep.Free = -1
	}
	return picked, sel, rep, nil
}

// entryCount is what one list entry brings over.
type entryCount struct {
	Entry   list.Entry `json:"entry"`
	Files   int        `json:"files"`
	Bytes   int64      `json:"bytes_to_copy"`
	Skipped int        `json:"skipped"`
	// Same counts files of scenes the destination has in another encode,
	// waiting for a decision.
	Same int `json:"same_scene,omitempty"`
	// NotOnSource means the source has no such performer or studio.
	NotOnSource bool `json:"not_on_source,omitempty"`
}

func waiting(cmd *cobra.Command) func() {
	return func() { fmt.Fprintln(cmd.ErrOrStderr(), "another apograph run is in progress; waiting for it") }
}

func bringOver(cmd *cobra.Command, g *globals, o bringOpts) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := g.load()
	if err != nil {
		return err
	}
	mode, err := o.modes.resolve(cfg)
	if err != nil {
		return err
	}
	if mode == modeMove && cfg.Quarantine.Dir == "" {
		return errors.New("move mode needs quarantine.dir; set it, or run with --copy")
	}
	env, closeAll, err := openEnv(ctx, g, cfg)
	if err != nil {
		return err
	}
	defer closeAll()
	out := cmd.OutOrStdout()
	if !g.json {
		env.Log = cmd.ErrOrStderr()
	}
	// A committed run holds the lock from the selection on, so two runs
	// never pick the same files.
	if o.commit {
		if err := openRun(ctx, cfg, env, o.command+" "+strings.Join(os.Args[1:], " "), mode == modeMove, waiting(cmd)); err != nil {
			return err
		}
	}
	nothingDone := func(err error) error {
		if env.Journal != nil {
			_ = env.Journal.Finish()
		}
		return err
	}

	picked, sel, rep, err := selectRun(ctx, env, o)
	if err != nil {
		return nothingDone(err)
	}
	if rep.Photos, err = planPhotos(ctx, env, cfg, o.entries, &rep); err != nil {
		return nothingDone(err)
	}
	need := rep.Bytes + rep.Photos.Bytes()
	if !g.json {
		if o.sync {
			printEntries(out, rep)
		} else {
			printFiles(out, sel)
		}
		printReplacing(out, rep.Items)
		printSame(out, rep.Same, mode)
		printStale(out, rep.Stale)
		printHeld(out, rep.Held)
		printSummary(out, sel, rep)
	}
	if !o.commit {
		if rep.Move, err = planMove(ctx, env, cfg, mode, picked, sel); err != nil {
			return err
		}
		rep.Verify = verifyBytes(rep.Move, sel, cfg.Verify)
		rep.Busy = busy(ctx, env)
		if cfg.Extras.Flatten && len(sel.Items) > 0 {
			if rep.Extras.Flatten, err = meta.Flatten(ctx, env.Dst, cfg.Layout.Brands, cfg.Layout.BrandStudios, false); err != nil {
				return fmt.Errorf("flatten: %w", err)
			}
		}
		if !g.json {
			printMovePlan(out, rep.Move)
			printCost(out, rep)
			printFlattenPlan(out, rep.Extras.Flatten)
		}
	}
	if rep.Free >= 0 && rep.Free < need {
		err := fmt.Errorf("staging has %s free, the copy needs %s", bytesize.Format(rep.Free), bytesize.Format(need))
		if o.commit {
			return nothingDone(err)
		}
		rep.Errors = append(rep.Errors, err.Error())
	}
	if !o.commit {
		if g.json {
			return writeJSON(out, rep)
		}
		fmt.Fprintln(out, "dry run: --commit carries it out")
		return nil
	}

	return commitRun(ctx, out, g, cfg, env, o, mode, picked, sel, &rep, func() error {
		return openRun(ctx, cfg, env, o.command+": the names of replacing files", false, waiting(cmd))
	})
}

// verifyBytes is what a committed run would read on each host: the files
// it brings over, and those already there that it would quarantine, as far
// as they get a checksum.
func verifyBytes(m *moveReport, sel *steps.Selection, v config.Verify) int64 {
	var n int64
	for _, c := range m.Checks {
		if v.ChecksumPresent() && c.Verified() && c.Instead == "" {
			n += c.Size
		}
	}
	for _, it := range sel.Items {
		if it.Conflict == "" {
			if v.ChecksumCopied() {
				n += it.Size
			}
			if it.Replaces != nil {
				// Its copy is checked before the old file makes way, too.
				n += it.Size
			}
		}
	}
	return n
}

// busy lists the maintenance keeping either host's disks busy.
func busy(ctx context.Context, env *steps.Env) []string {
	var out []string
	add := func(side string, fs files.FS) {
		if r, ok := fs.(files.Runner); ok {
			for _, l := range storage.Busy(ctx, r) {
				out = append(out, side+": "+l)
			}
		}
	}
	add("source", env.SrcFS)
	if !env.SameHost {
		add("destination", env.DstFS)
	}
	return out
}

// printFlattenPlan names the studios flatten would change as the
// destination is now; those the run brings may add to them.
func printFlattenPlan(w io.Writer, f *meta.Flattened) {
	if f == nil || f.Empty() {
		return
	}
	fmt.Fprintf(w, "flatten would change studios on the whole destination server: %d relinked, %s created, %d deleted (`apograph flatten` lists them)\n",
		len(f.Relinked), text.Count(len(f.Created), "brand"), len(f.Deleted))
}

func printCost(w io.Writer, rep runReport) {
	if rep.Verify > 0 {
		fmt.Fprintf(w, "verify: the checksums read %s on each host\n", bytesize.Format(rep.Verify))
	}
	for _, b := range rep.Busy {
		fmt.Fprintf(w, "warning: %s; copying and verifying will be slow until it is done\n", b)
	}
}

// commitRun carries a run out once selected: copy, place, metadata,
// extras, verify and quarantine, then the report and the list.
func commitRun(ctx context.Context, out io.Writer, g *globals, cfg *config.Config, env *steps.Env, o bringOpts, mode string,
	picked *picked, sel *steps.Selection, rep *runReport, reopen func() error) error {
	rep.Committed = true
	started := time.Now()
	placed, runErr := carryOut(ctx, env, sel, rep)
	rep.placed = placed
	cut := func() bool { return ctx.Err() != nil || errors.Is(runErr, ssh.ErrDown) }
	note := func(err error) {
		if err != nil {
			rep.Errors = append(rep.Errors, err.Error())
			runErr = errors.Join(runErr, err)
		}
	}
	note(finishing(ctx, env, cfg, o, picked, placed, rep, cut))
	if !cut() {
		var err error
		rows, same := moveRows(mode, sel, placed)
		rep.Move, err = carryMove(ctx, env, cfg, mode, picked, rows, same, o.agreed, !keepJournal(ctx, runErr))
		if errors.Is(err, errVerifyCut) && !keepJournal(context.Background(), runErr) {
			// What was placed stands; only the verify is lost.
			if ferr := env.Journal.Finish(); ferr != nil {
				return errors.Join(err, ferr)
			}
			if ferr := forgetAfterCut(env, placed); ferr != nil {
				err = errors.Join(err, ferr)
			}
			return fmt.Errorf("placed %s; %w", text.Count(rep.Placed, "file"), err)
		}
		note(err)
	}
	if keepJournal(ctx, runErr) {
		if rep.Move != nil && rep.Move.settled {
			return cutQuarantining(ctx, env, placed, rep, runErr)
		}
		return endJournal(ctx, env.Journal, runErr)
	}
	if err := env.Journal.Finish(); err != nil {
		return err
	}
	if len(rep.adopted) > 0 {
		note(settleNames(ctx, env, reopen, placed, rep, o.agreed))
	}
	var err error
	if rep.Placed > 0 || (rep.Extras.Photos != nil && rep.Extras.Photos.Placed > 0) || len(rep.Errors) > 0 || moveLine(rep.Move) != "" {
		if rep.Report, err = writeReport(ctx, env, cfg, o.entries, started, rep); err != nil {
			runErr = errors.Join(runErr, err)
		}
	}
	if o.track && cfg.List != "" {
		if rep.Listed, err = list.Add(cfg.List, o.entries); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("adding to the list: %w", err))
		}
	}
	if err := printDone(out, g, *rep); err != nil {
		return err
	}
	return runErr
}

// settleNames has the server forget the replaced files, which frees their
// names, and gives those to the files that replaced them. It is a journal
// of its own: the run before it stands whatever happens here.
func settleNames(ctx context.Context, env *steps.Env, reopen func() error, placed []*steps.Item, rep *runReport, agreed *agreement) error {
	// The lock comes first: another run must not plan these files between.
	if err := reopen(); err != nil {
		return err
	}
	if err := steps.Forget(ctx, env, placed); err != nil {
		return endJournal(ctx, env.Journal, err)
	}
	renames, err := replan(ctx, env, rep.touched, agreed.renames(placed))
	rep.Renames = append(rep.Renames, renames...)
	rep.Renamed = len(rep.Renames)
	return endJournal(ctx, env.Journal, err)
}

// cutQuarantining ends a run cut while it moved the originals aside: the
// copies stand, and an undo puts only the originals back.
func cutQuarantining(ctx context.Context, env *steps.Env, placed []*steps.Item, rep *runReport, runErr error) error {
	err := endJournal(ctx, env.Journal, runErr)
	return errors.Join(fmt.Errorf("placed %s, and their copies stay; the run was cut off while moving originals to the quarantine: %w",
		text.Count(rep.Placed, "file"), err), forgetAfterCut(env, placed))
}

// forgetAfterCut drops the replaced files' records though the run was cut:
// its replacements stand.
func forgetAfterCut(env *steps.Env, placed []*steps.Item) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return steps.Forget(ctx, env, placed)
}

func printDone(w io.Writer, g *globals, rep runReport) error {
	if g.json {
		return writeJSON(w, rep)
	}
	fmt.Fprintf(w, "placed %s, renamed %d\n", text.Count(rep.Placed, "file"), rep.Renamed)
	for _, r := range rep.Replaced {
		fmt.Fprintf(w, "replaced %s\n", r)
	}
	if len(rep.Replaced) > 0 {
		fmt.Fprintln(w, "the replaced files are in the destination's quarantine (`apograph quarantine`)")
	}
	for _, r := range rep.Renames {
		fmt.Fprintf(w, "renamed %s\n", r)
	}
	printExtras(w, rep.Extras)
	printMoveDone(w, rep.Move)
	if rep.Report != "" {
		fmt.Fprintf(w, "report: %s\n", rep.Report)
	}
	for _, e := range rep.Listed {
		fmt.Fprintf(w, "added to the list: %s\n", e)
	}
	return nil
}

func countEntries(entries []list.Entry, picked *picked, sel *steps.Selection) []entryCount {
	counts := make([]entryCount, len(entries))
	missing := map[string]bool{}
	for _, e := range picked.Missing {
		missing[e.String()] = true
	}
	for i, e := range entries {
		counts[i].Entry = e
		counts[i].NotOnSource = missing[e.String()]
	}
	for _, it := range sel.Items {
		for _, i := range picked.Owners[it.SceneID] {
			c := &counts[i]
			switch {
			case it.Conflict != "":
				c.Skipped++
			default:
				c.Files++
				if !it.InStaging {
					c.Bytes += it.Size
				}
			}
		}
	}
	for _, s := range sel.Same {
		if undecided(s) {
			for _, i := range picked.Owners[s.SceneID()] {
				counts[i].Same++
			}
		}
	}
	return counts
}

func carryOut(ctx context.Context, env *steps.Env, sel *steps.Selection, rep *runReport) ([]*steps.Item, error) {
	var errs []error
	ready, err := steps.Copy(ctx, env, sel)
	if err != nil {
		errs = append(errs, err)
		if ctx.Err() != nil || errors.Is(err, ssh.ErrDown) {
			return nil, errors.Join(errs...)
		}
	}
	placed, err := steps.Place(ctx, env, ready)
	rep.Placed = len(placed)
	if err != nil {
		errs = append(errs, err)
	}
	missing, err := steps.Scan(ctx, env, placed)
	if err != nil {
		// Without the scan nothing says which files the server knows.
		errs = append(errs, err)
		missing = placed
	}
	for _, it := range missing {
		errs = append(errs, fmt.Errorf("the destination did not pick up %s", it.Dst))
	}
	for _, e := range errs {
		rep.Errors = append(rep.Errors, e.Error())
	}
	known := placed[:0:0]
	for _, it := range placed {
		if !slices.Contains(missing, it) {
			known = append(known, it)
		}
	}
	// Replacing files the scan missed go through Adopt too, which takes
	// back what cannot join the replaced file's scene.
	for _, it := range missing {
		if it.Replaces != nil && !slices.Contains(known, it) {
			known = append(known, it)
		}
	}
	if ctx.Err() == nil && !errors.Is(errors.Join(errs...), ssh.ErrDown) {
		before := len(known)
		if known, rep.adopted, err = steps.Adopt(ctx, env, known); err != nil {
			errs = append(errs, err)
			rep.Errors = append(rep.Errors, err.Error())
		}
		rep.Placed -= before - len(known)
	}
	rep.Replaced = replacedLines(known)
	return known, errors.Join(errs...)
}

func printFiles(w io.Writer, sel *steps.Selection) {
	for _, it := range sel.Items {
		state := "copy "
		switch {
		case it.Conflict != "":
			state = "SKIP "
		case it.InStaging:
			state = "place"
		}
		fmt.Fprintf(w, "%s %s\n      -> %s\n      oshash %s\n", state, it.Src, it.Dst, it.Oshash)
		if it.Replaces != nil && it.Conflict == "" {
			fmt.Fprintln(w, "      for now: it gets its final name once the replaced file's is free")
		}
		if it.Conflict != "" {
			fmt.Fprintf(w, "      %s\n", it.Conflict)
		}
	}
}

func printEntries(w io.Writer, rep runReport) {
	current, found := 0, 0
	for _, c := range rep.Entries {
		if c.NotOnSource {
			continue
		}
		found++
		if c.Files+c.Skipped+c.Same == 0 {
			current++
			continue
		}
		fmt.Fprintf(w, "%s: %s (%s to copy)", c.Entry, text.Count(c.Files, "file"), bytesize.Format(c.Bytes))
		if c.Skipped > 0 {
			fmt.Fprintf(w, ", %d skipped: name taken", c.Skipped)
		}
		if c.Same > 0 {
			fmt.Fprintf(w, ", %d waiting for a decision", c.Same)
		}
		fmt.Fprintln(w)
	}
	for _, c := range rep.Entries {
		if c.NotOnSource {
			fmt.Fprintf(w, "the source has no %s\n", c.Entry)
		}
	}
	fmt.Fprintf(w, "%d of %s up to date\n", current, text.Count(found, "entry"))
}

func printSummary(w io.Writer, sel *steps.Selection, rep runReport) {
	if n := len(rep.Waiting); n > 0 {
		defer fmt.Fprintf(w, "%s of an earlier run still waiting for metadata: --commit finishes that, whatever the run selects\n", text.Count(n, "file"))
	}
	conflicts := 0
	for _, it := range sel.Items {
		if it.Conflict != "" {
			conflicts++
		}
	}
	fmt.Fprintf(w, "%s: %s to bring over (%s to copy), %d already on the destination",
		text.Count(rep.Scenes, "scene"), text.Count(len(sel.Items)-conflicts, "file"), bytesize.Format(rep.Bytes), rep.Present)
	if conflicts > 0 {
		fmt.Fprintf(w, ", %d skipped: name taken", conflicts)
	}
	if n := len(rep.Same); n > 0 {
		fmt.Fprintf(w, ", %d with another encode of the scene there or coming", n)
	}
	if n := len(rep.Excluded); n > 0 {
		fmt.Fprintf(w, ", %d left out by exclude", n)
	}
	if n := len(rep.Restored); n > 0 {
		fmt.Fprintf(w, ", %d left alone since restored from quarantine", n)
	}
	if n := len(rep.Stale); n > 0 {
		fmt.Fprintf(w, ", %d renamed on the destination", n)
	}
	if n := len(rep.Held); n > 0 {
		fmt.Fprintf(w, ", %d held on the destination by another tool", n)
	}
	if rep.Free >= 0 {
		fmt.Fprintf(w, "; staging has %s free", bytesize.Format(rep.Free))
	}
	fmt.Fprintln(w)
	if p := rep.Photos; p != nil && len(p.Items)+p.Present > 0 {
		skipped := 0
		for _, it := range p.Items {
			if it.Conflict != "" {
				skipped++
			}
		}
		fmt.Fprintf(w, "photo sets: %d to bring over (%s), %d already on the destination", len(p.Items)-skipped, bytesize.Format(p.Bytes()), p.Present)
		if skipped > 0 {
			fmt.Fprintf(w, ", %d skipped: name taken", skipped)
		}
		fmt.Fprintln(w)
	}
}

func printExtras(w io.Writer, x extrasReport) {
	if f := x.Flatten; f != nil && !f.Empty() {
		fmt.Fprintf(w, "flatten: %s relinked, %s created, %d deleted\n", text.Count(len(f.Relinked), "studio"), text.Count(len(f.Created), "brand"), len(f.Deleted))
	}
	if x.Previews > 0 {
		fmt.Fprintf(w, "previews: %s copied\n", text.Count(x.Previews, "file"))
	}
	if x.Generated > 0 {
		fmt.Fprintf(w, "generated for %s\n", text.Count(x.Generated, "scene"))
	}
	if p := x.Photos; p != nil {
		fmt.Fprintf(w, "photo sets: %d placed; %s and %s tagged\n", p.Placed, text.Count(p.Galleries, "gallery"), text.Count(p.Images, "image"))
	}
	if l := x.Links; l != nil {
		fmt.Fprintf(w, "links: %d made, %d re-pointed, %d removed, %d unchanged, %d skipped: name taken by another file, %d skipped: file not readable\n",
			l.Made, l.Repointed, l.Removed, l.Kept, len(l.NotOurs), len(l.Unreadable))
	}
	for _, s := range x.Skipped {
		fmt.Fprintf(w, "skipped %s\n", s)
	}
}

// newEnv is what the config alone says of a run; the connections are missing.
func newEnv(cfg *config.Config) (*steps.Env, error) {
	rules, err := plan.RulesFrom(cfg.Layout)
	if err != nil {
		return nil, err
	}
	switch {
	case rules.DestRoot == "":
		return nil, errors.New("layout.dest_root is not set")
	case cfg.Destination.Staging == "":
		return nil, errors.New("destination.staging is not set")
	case cfg.Source.SSH.Host == "" || cfg.Destination.SSH.Host == "":
		return nil, errors.New("source.ssh.host and destination.ssh.host are both needed")
	}
	srcPaths, err := pathmap.New(cfg.Source.Paths)
	if err != nil {
		return nil, fmt.Errorf("source.paths: %w", err)
	}
	dstPaths, err := pathmap.New(cfg.Destination.Paths)
	if err != nil {
		return nil, fmt.Errorf("destination.paths: %w", err)
	}
	limit, err := cfg.Copy.Limit()
	if err != nil {
		return nil, err
	}
	s, d := cfg.Source.SSH, cfg.Destination.SSH
	return &steps.Env{
		Quarantine: cfg.Quarantine.Dir,
		Waiting:    waitingFile(cfg),
		SameHost:   s.Host == d.Host && s.Port == d.Port,
		Sidecars:   cfg.Extras.Subtitles,
		Rules:      rules,
		SrcPaths:   srcPaths, DstPaths: dstPaths, Staging: cfg.Destination.Staging, Streams: cfg.Copy.Streams,
		Target: copyTarget(cfg), BWLimit: limit, Gentle: cfg.Verify.Gentle, Exclude: cfg.ExcludeFiles, Same: sameRules(cfg.SameScene), DstQuarantine: cfg.Quarantine.DestinationDir,
	}, nil
}

func waitingFile(cfg *config.Config) meta.PendingFile {
	return meta.PendingFile{Path: filepath.Join(cfg.Journal, meta.PendingName), From: cfg.Source.Server.URL, To: cfg.Destination.Server.URL}
}

// openEnv connects to both servers and both hosts.
func openEnv(ctx context.Context, g *globals, cfg *config.Config) (*steps.Env, func(), error) {
	var closers []func()
	closeAll := func() {
		for i := len(closers) - 1; i >= 0; i-- {
			closers[i]()
		}
	}
	fail := func(err error) (*steps.Env, func(), error) {
		closeAll()
		return nil, nil, err
	}
	env, err := newEnv(cfg)
	if err != nil {
		return fail(err)
	}
	if env.Durations, err = durationsFor(cfg); err != nil {
		return fail(err)
	}
	p := g.prompter()
	if env.Src, err = dialServer(ctx, "source", cfg.Source.Server, p); err != nil {
		return fail(err)
	}
	if env.Dst, err = dialDestination(ctx, cfg, env.DstPaths, p); err != nil {
		return fail(err)
	}
	srcFS, err := dialFS(ctx, cfg.Source.SSH)
	if err != nil {
		return fail(fmt.Errorf("source host: %w", err))
	}
	closers = append(closers, func() { _ = srcFS.Close() })
	if env.DstFS, err = dialFS(ctx, cfg.Destination.SSH); err != nil {
		return fail(fmt.Errorf("destination host: %w", err))
	}
	closers = append(closers, func() { _ = env.DstFS.Close() })
	streamer, ok := srcFS.(files.Streamer)
	if !ok {
		return fail(errors.New("the source host cannot run rsync"))
	}
	env.SrcFS = streamer
	return env, closeAll, nil
}

func copyTarget(cfg *config.Config) steps.Target {
	host, port := cfg.CopyTarget()
	return steps.Target{User: cfg.Destination.SSH.User, Host: host, Port: port, Key: cfg.Copy.Key}
}
