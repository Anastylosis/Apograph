package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/doctor"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/meta"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/steps"
)

type runOpts struct {
	performers []string
	studios    []string
	fallback   string
	commit     bool
	noIdentify bool
}

func newRunCmd(g *globals) *cobra.Command {
	o := &runOpts{}
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Bring a performer's or studio's files over to the destination",
		Long: "Select the scenes of --performer and --studio on the source, keep the files the " +
			"destination does not have (by oshash), copy them into destination.staging, move " +
			"each to its planned name, and have the destination scan them. Without --commit " +
			"it only shows what it would do.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runRun(cmd, g, o) },
	}
	f := cmd.Flags()
	f.StringArrayVar(&o.performers, "performer", nil, "select a performer's scenes (repeatable)")
	f.StringArrayVar(&o.studios, "studio", nil, "select a studio's scenes, sub-studios included (repeatable)")
	f.StringVar(&o.fallback, "fallback", "", "top folder for scenes with no studio (default: the first name selected)")
	f.BoolVar(&o.commit, "commit", false, "carry the run out")
	f.BoolVar(&o.noIdentify, "no-identify", false, "do not run Identify on the destination")
	return cmd
}

type runReport struct {
	Scenes    int          `json:"scenes"`
	Present   int          `json:"already_on_destination"`
	Items     []steps.Item `json:"items"`
	Bytes     int64        `json:"bytes_to_copy"`
	Free      int64        `json:"staging_free"`
	Committed bool         `json:"committed"`
	Placed    int          `json:"placed"`
	Meta      *meta.Result `json:"metadata,omitempty"`
	Renamed   int          `json:"renamed"`
	Report    string       `json:"report,omitempty"`
	Errors    []string     `json:"errors,omitempty"`
}

func runRun(cmd *cobra.Command, g *globals, o *runOpts) error {
	if len(o.performers)+len(o.studios) == 0 {
		return errors.New("select something with --performer or --studio")
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := g.load()
	if err != nil {
		return err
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

	fallback := o.fallback
	if fallback == "" {
		fallback = append(append([]string{}, o.performers...), o.studios...)[0]
	}
	inputs, err := selectScenes(ctx, env.Src, o.performers, o.studios, fallback)
	if err != nil {
		return err
	}
	sel, err := steps.Select(ctx, env, inputs)
	if err != nil {
		return err
	}
	rep := runReport{Scenes: sel.Scenes, Present: len(sel.Present), Items: sel.Items, Bytes: sel.Bytes()}
	if rep.Free, err = env.DstFS.FreeSpace(ctx, env.Staging); err != nil {
		rep.Free = -1
	}
	if !g.json {
		printSelection(out, sel, rep)
	}
	if rep.Free >= 0 && rep.Free < rep.Bytes {
		err := fmt.Errorf("staging has %s free, the copy needs %s", doctor.Bytes(rep.Free), doctor.Bytes(rep.Bytes))
		if o.commit {
			return err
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

	if env.Journal, err = journal.Open(cfg.Journal, "run "+strings.Join(os.Args[1:], " ")); err != nil {
		return err
	}
	rep.Committed = true
	started := time.Now()
	placed, runErr := carryOut(ctx, env, sel, &rep)
	if ctx.Err() == nil && !errors.Is(runErr, ssh.ErrDown) {
		var err error
		rep.Meta, rep.Renamed, err = afterPlacing(ctx, env, cfg, o, inputs, placed)
		if err != nil {
			rep.Errors = append(rep.Errors, err.Error())
			runErr = errors.Join(runErr, err)
		}
	}
	if ctx.Err() != nil || errors.Is(runErr, ssh.ErrDown) {
		env.Journal.Abandon()
		return fmt.Errorf("%w; the run was cut off, `apograph undo` reverses what it did", runErr)
	}
	if err := env.Journal.Finish(); err != nil {
		return err
	}
	if rep.Report, err = writeReport(ctx, env, cfg, o, started, &rep); err != nil {
		runErr = errors.Join(runErr, err)
	}
	if g.json {
		if err := writeJSON(out, rep); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(out, "placed %d files, renamed %d\n", rep.Placed, rep.Renamed)
		if rep.Report != "" {
			fmt.Fprintf(out, "report: %s\n", rep.Report)
		}
	}
	if runErr != nil {
		return runErr
	}
	return nil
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
		errs = append(errs, err)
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
	return known, errors.Join(errs...)
}

func printSelection(w io.Writer, sel *steps.Selection, rep runReport) {
	conflicts := 0
	for _, it := range sel.Items {
		state := "copy "
		switch {
		case it.Conflict != "":
			state = "SKIP "
			conflicts++
		case it.InStaging:
			state = "place"
		}
		fmt.Fprintf(w, "%s %s\n      -> %s\n", state, it.Src, it.Dst)
		if it.Conflict != "" {
			fmt.Fprintf(w, "      %s\n", it.Conflict)
		}
	}
	fmt.Fprintf(w, "%d scenes: %d files to bring over (%s to copy), %d already on the destination",
		rep.Scenes, len(sel.Items)-conflicts, doctor.Bytes(rep.Bytes), rep.Present)
	if conflicts > 0 {
		fmt.Fprintf(w, ", %d skipped: name taken", conflicts)
	}
	if rep.Free >= 0 {
		fmt.Fprintf(w, "; staging has %s free", doctor.Bytes(rep.Free))
	}
	fmt.Fprintln(w)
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
	rules, err := plan.RulesFrom(cfg.Layout)
	if err != nil {
		return fail(err)
	}
	switch {
	case rules.DestRoot == "":
		return fail(errors.New("layout.dest_root is not set"))
	case cfg.Destination.Staging == "":
		return fail(errors.New("destination.staging is not set"))
	case cfg.Source.SSH.Host == "" || cfg.Destination.SSH.Host == "":
		return fail(errors.New("source.ssh.host and destination.ssh.host are both needed"))
	}
	durations, err := durationsFor(cfg)
	if err != nil {
		return fail(err)
	}
	srcPaths, err := pathmap.New(cfg.Source.Paths)
	if err != nil {
		return fail(fmt.Errorf("source.paths: %w", err))
	}
	dstPaths, err := pathmap.New(cfg.Destination.Paths)
	if err != nil {
		return fail(fmt.Errorf("destination.paths: %w", err))
	}
	p := g.prompter()
	src, err := openServer(ctx, "source", cfg.Source.Server, p)
	if err != nil {
		return fail(err)
	}
	dst, err := openServer(ctx, "destination", cfg.Destination.Server, p)
	if err != nil {
		return fail(err)
	}
	srcFS, err := openFS(ctx, cfg.Source.SSH)
	if err != nil {
		return fail(fmt.Errorf("source host: %w", err))
	}
	closers = append(closers, func() { _ = srcFS.Close() })
	dstFS, err := openFS(ctx, cfg.Destination.SSH)
	if err != nil {
		return fail(fmt.Errorf("destination host: %w", err))
	}
	closers = append(closers, func() { _ = dstFS.Close() })
	streamer, ok := srcFS.(files.Streamer)
	if !ok {
		return fail(errors.New("the source host cannot run rsync"))
	}
	host, port := cfg.CopyTarget()
	return &steps.Env{
		Rules: rules, Durations: durations, Src: src, Dst: dst, SrcFS: streamer, DstFS: dstFS,
		SrcPaths: srcPaths, DstPaths: dstPaths, Staging: cfg.Destination.Staging, Streams: cfg.Copy.Streams,
		Target: steps.Target{User: cfg.Destination.SSH.User, Host: host, Port: port, Key: cfg.Copy.Key},
	}, closeAll, nil
}
