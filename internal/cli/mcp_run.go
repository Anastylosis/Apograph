package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/steps"
	"github.com/Anastylosis/Apograph/internal/text"
	"github.com/Anastylosis/shared/bytesize"
)

// runPreview is what apply_run carries out.
type runPreview struct {
	entries []list.Entry
	// sync tolerates names the source does not know.
	sync   bool
	agreed *agreement
	// files are the source files of the numbered rows, from row 1, and
	// scenes their scenes, as the AI saw them.
	files, scenes []string
}

const runUndo = "A finished run is not undone as a whole. Originals and replaced files are in quarantine, and preview_restore puts them back until a purge; the files brought over stay. " +
	"A run cut off while it moved files is reversed with preview_undo."

// runAlso is what else a run does, in words that name nothing.
func (m *mcpServer) runAlso(sel *steps.Selection, rep *runReport) []string {
	var out []string
	add := func(s string) { out = append(out, s) }
	coming, replacing := 0, 0
	for _, it := range sel.Items {
		if it.Conflict == "" {
			coming++
			if it.Replaces != nil {
				replacing++
			}
		}
	}
	if m.cfg.Mode == modeMove {
		add("mode is move: once a file is verified on the destination, its original on the source, with its subtitles, goes to quarantine there. Nothing is deleted")
	} else {
		add("mode is copy: the originals stay on the source")
	}
	if replacing > 0 {
		add("the files that are replaced go to the destination's quarantine. Subtitles beside one go on with the new file, or to quarantine too when it has some of the same name")
	}
	if coming > 0 {
		add("the destination's media server scans the new files, and they get the source's metadata" + map[bool]string{true: " or, where a stash-box knows them, its metadata", false: ""}[len(m.cfg.Identify.StashBoxes) > 0] +
			"; performers, studios and tags are created when missing. A new file's final name follows that metadata, so it may differ from the one shown. No older file is renamed; preview_replan does that")
		if m.cfg.Extras.Previews {
			add("previews are copied from the source's media server")
		}
		if m.cfg.Extras.Generate {
			add("the destination's media server generates covers, previews and phashes for the new files, which can take long")
		}
	}
	if p := rep.Photos; p != nil && slices.ContainsFunc(p.Items, func(it steps.Item) bool { return it.Conflict == "" }) {
		add("photo sets are copied, scanned and tagged; their originals stay")
	}
	if m.cfg.Extras.Flatten || m.cfg.Extras.Links != "" {
		add("a run from here leaves out what goes over the whole destination library: " + toolPreFlatten + " and " + toolPreLinks + " do it")
	}
	add("nothing is added to the list, and a report is written on this computer")
	return out
}

func (m *mcpServer) applyRun(ctx context.Context, req *mcp.CallToolRequest, in applyArgs) (mcpJob, error) {
	return applying(ctx, m, req, toolRun, in.Preview, in.Only, func(p *runPreview) int { return len(p.files) },
		func(ctx context.Context, j *job, p *runPreview, wanted func(int) bool, out *mcpApplied) error {
			keep := map[string]bool{}
			for i, f := range p.files {
				keep[f] = wanted(i + 1)
			}
			agreed := p.agreed.only(keep)
			env, closeAll, err := m.changingEnv(ctx, j)
			if err != nil {
				return err
			}
			defer closeAll()
			rep, ran, err := m.runAgreed(ctx, j, env, p, agreed)
			if ran {
				m.ranRows(p, wanted, agreed, rep, out)
			}
			return err
		})
}

// runAgreed is a committed run held to what was agreed. ran is false when it
// ended before anything was copied.
func (m *mcpServer) runAgreed(ctx context.Context, j *job, env *steps.Env, p *runPreview, agreed *agreement) (rep *runReport, ran bool, err error) {
	if err := m.openJournal(ctx, j, env, toolRun, m.cfg.Mode == modeMove); err != nil {
		return nil, false, err
	}
	nothingDone := func(err error) (*runReport, bool, error) {
		return nil, false, errors.Join(err, env.Journal.Finish())
	}
	o := bringOpts{command: "run", entries: p.entries, sync: p.sync, commit: true, agreed: agreed}
	picked, sel, r, err := selectRun(ctx, env, o)
	if err != nil {
		return nothingDone(err)
	}
	if r.Photos, err = planPhotos(ctx, env, m.cfg, p.entries, &r); err != nil {
		return nothingDone(err)
	}
	if err := agreed.hold(ctx, env, sel, r.Photos); err != nil {
		return nothingDone(err)
	}
	r.Items, r.Bytes = sel.Items, sel.Bytes()
	if need := r.Bytes + r.Photos.Bytes(); r.Free >= 0 && r.Free < need {
		return nothingDone(&mcpError{Code: codeFailed, Message: fmt.Sprintf("staging has %s free, the copy needs %s; nothing was done", bytesize.Format(r.Free), bytesize.Format(need))})
	}
	err = commitRun(ctx, io.Discard, &globals{}, m.cfg, env, o, m.cfg.Mode, picked, sel, &r, func() error {
		err := openRun(ctx, m.cfg, env, "mcp "+toolRun+": the names of replacing files", false, func() {})
		if err == nil {
			j.journal = env.Journal
		}
		return err
	})
	return &r, true, err
}

// ranRows tells what became of each row.
func (m *mcpServer) ranRows(p *runPreview, wanted func(int) bool, agreed *agreement, rep *runReport, out *mcpApplied) {
	now := map[string]string{}
	for _, it := range rep.placed {
		now[it.Src] = it.Dst
	}
	if rep.Photos != nil {
		for _, it := range rep.Photos.Placed() {
			now[it.Src] = it.Dst
		}
	}
	renamed := map[string]string{}
	for _, r := range rep.Renames {
		renamed[r.From] = r.To
	}
	// Once each: a name one file leaves may be the one another gets.
	for src, dst := range now {
		if to, ok := renamed[dst]; ok {
			now[src] = to
		}
	}
	moved, problem := map[string]bool{}, map[string]string{}
	verified := false
	if rep.Move != nil {
		verified = rep.Move.Quarantined != nil
		if verified {
			for _, f := range rep.Move.Quarantined.Moved {
				moved[f] = true
			}
		}
		for _, c := range rep.Move.Checks {
			problem[c.Src] = c.Problem
		}
	}
	for i, src := range p.files {
		if !wanted(i + 1) {
			continue
		}
		o := mcpOutcome{Row: i + 1, Scene: p.scenes[i], Name: m.value(src, 2*mcpText), Now: m.value(now[src], 2*mcpText)}
		_, item := agreed.items[src]
		_, photo := agreed.photos[src]
		_, came := now[src]
		switch {
		case moved[src]:
			o.What = outMoved
		case came && item && m.cfg.Mode == modeMove:
			o.What, o.Why = outKept, m.text(problem[src], mcpText)
		case came:
			o.What = outBrought
		case agreed.changed[src]:
			o.What = outChanged
		case item || photo:
			o.What = outNotReached
			if rep.Move != nil {
				o.What = outFailed
			}
		case problem[src] != "":
			o.What, o.Why = outFailed, m.text(problem[src], mcpText)
		default:
			o.What = outNotReached
		}
		out.add(o)
	}
	out.ErrorCount, out.Errors = len(rep.Errors), m.texts(rep.Errors)
	out.Report = m.value(rep.Report, 2*mcpText)
	if n := rep.Renamed; n > 0 {
		out.Summary = append(out.Summary, text.Count(n, "new file")+" renamed by the metadata")
	}
	if n := len(rep.Replaced); n > 0 {
		out.Summary = append(out.Summary, text.Count(n, "file")+" replaced; the old ones are in the destination's quarantine")
	}
	if len(moved) > 0 {
		out.Summary = append(out.Summary, text.Count(len(moved), "original")+" in the source's quarantine. A clean on the source's media server makes it forget them")
	}
	if m.cfg.Extras.Flatten || m.cfg.Extras.Links != "" {
		out.Summary = append(out.Summary, "flatten and links were left out; "+toolPreFlatten+" and "+toolPreLinks+" show what they would do")
	}
	slices.Sort(out.Summary)
}
