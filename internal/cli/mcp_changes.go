package cli

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/meta"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/steps"
	"github.com/Anastylosis/shared/bytesize"
	"github.com/Anastylosis/shared/previews"
	"github.com/Anastylosis/shared/visible"
)

// mcpChanges is a preview of anything but a run.
type mcpChanges struct {
	mcpNext
	Total   int            `json:"rows_to_carry_out" jsonschema:"rows with a number; the others are left alone, or follow from them"`
	Counts  map[string]int `json:"counts" names:"none" jsonschema:"rows by what"`
	Entry   string         `json:"entry,omitempty" names:"none"`
	Missing []string       `json:"not_there,omitempty" names:"none" jsonschema:"entries of the list the destination has nothing under"`
	Rows    []mcpChange    `json:"rows"`
}

type mcpChange struct {
	Row   int    `json:"row,omitempty" jsonschema:"its number for only; none when nothing would be done with it on its own"`
	What  string `json:"what" names:"none"`
	Side  string `json:"side,omitempty" names:"none"`
	Scene string `json:"scene,omitempty" names:"none" jsonschema:"the scene's id on the destination's media server"`
	Size  string `json:"size,omitempty" names:"none"`
	// Holds is what an unmatch would clear, without the values.
	Holds []string `json:"holds,omitempty" names:"none"`
	Name  string   `json:"name,omitempty" names:"hide"`
	From  string   `json:"from,omitempty" names:"hide"`
	To    string   `json:"to,omitempty" names:"hide"`
	More  []string `json:"details,omitempty" names:"hide"`
	Why   string   `json:"why,omitempty" names:"hide"`
}

type changesResult struct {
	tool string // that carries it out
	head mcpChanges
	rows []mcpChange
}

func (r *changesResult) part(offset int, room *int) (*mcpChanges, int) {
	out, next := r.head, 0
	out.Rows, next = previews.Part(r.rows, offset, mcpRows, room)
	return &out, next
}

func (r *changesResult) add(numbered bool, c mcpChange) {
	if numbered {
		r.head.Total++
		c.Row = r.head.Total
	}
	if r.head.Counts == nil {
		r.head.Counts = map[string]int{}
	}
	r.head.Counts[c.What]++
	r.rows = append(r.rows, c)
}

// long is a name or a path, shown whole unless it is absurd.
func (m *mcpServer) long(t string) string { return m.value(t, 2*mcpText) }

// changesJob runs a preview; work fills the result and gives what to keep
// for the tool that carries it out.
func (m *mcpServer) changesJob(ctx context.Context, req *mcp.CallToolRequest, tool, apply, command string, work func(ctx context.Context, j *job, r *changesResult) (any, error)) (mcpJob, error) {
	return m.start(ctx, req, tool, nil, func(ctx context.Context, j *job) (any, error) {
		r := &changesResult{tool: apply, head: mcpChanges{Counts: map[string]int{}}}
		value, err := work(ctx, j, r)
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return nil, m.lookFailed(err)
		}
		also, undo, blocked := r.head.Also, r.head.Undo, r.head.Blocked
		r.head.mcpNext = m.offer(apply, value, r.head.Total, command).blocked(blocked)
		r.head.Also, r.head.Undo = also, undo
		return r, nil
	})
}

func (m *mcpServer) lookFailed(err error) error {
	var known *coded
	var plain *mcpError
	if errors.As(err, &known) || errors.As(err, &plain) || errors.Is(err, server.ErrNotFound) {
		return err
	}
	return &coded{code: codeFailed, say: "the preview cannot be made", err: err}
}

// replan

type replanArgs struct {
	Entry     string `json:"entry,omitempty" jsonschema:"an entry's id from show_list; give one of the three, or none for the whole list"`
	Performer string `json:"performer,omitempty" jsonschema:"a performer's name as the destination's media server has it"`
	Studio    string `json:"studio,omitempty" jsonschema:"a studio's name as the destination's media server has it"`
}

type replanPreview struct {
	entries []list.Entry
	rows    []plan.Row
	files   map[string][]string // each video with its subtitles, by its path
	stamps  map[place]files.Info
}

// moving completes the preview with the files that go with each row, and how
// they look on disk.
func (p *replanPreview) moving(ctx context.Context, env *steps.Env) error {
	disk := files.NewListings(env.DstFS)
	p.files = map[string][]string{}
	var places []place
	for _, r := range p.rows {
		subs, err := steps.Subtitles(ctx, disk, r.Src)
		if err != nil {
			return err
		}
		p.files[r.Src] = append([]string{r.Src}, subs...)
		for _, f := range p.files[r.Src] {
			places = append(places, place{"destination", f})
		}
	}
	var err error
	p.stamps, err = stampsOf(ctx, env, places)
	return err
}

// same says whether r would be renamed now just as p has it.
func (p *replanPreview) same(now *replanPreview, r plan.Row) bool {
	i := slices.IndexFunc(p.rows, func(x plan.Row) bool { return x.Src == r.Src })
	if i < 0 || p.rows[i].Dst != r.Dst || p.rows[i].Oshash != r.Oshash || p.rows[i].SceneID != r.SceneID || !slices.Equal(p.files[r.Src], now.files[r.Src]) {
		return false
	}
	return !slices.ContainsFunc(p.files[r.Src], func(f string) bool {
		was, is := p.stamps[place{"destination", f}], now.stamps[place{"destination", f}]
		return was.Size != is.Size || !was.ModTime.Equal(is.ModTime)
	})
}

// replanNow plans the renames of entries.
func (m *mcpServer) replanNow(ctx context.Context, j *job, env *steps.Env, entries []list.Entry, tolerate bool) (*replanPreview, *picked, error) {
	const reading = "reading scenes from the destination"
	j.Progress(reading, 0, 0)
	sel, err := selectEntries(server.WithSteps(ctx, func(done, total int) { j.Progress(reading, done, total) }), env.Dst, entries, tolerate, nil)
	if errors.Is(err, server.ErrNotFound) {
		return nil, nil, err
	}
	if err != nil {
		return nil, nil, &coded{code: codeServer, say: "reading from the destination's media server failed", err: err}
	}
	rows, err := steps.PlanReplan(ctx, env, sel.Inputs)
	if err != nil {
		return nil, nil, m.planFailed(ctx, "the names cannot be planned", err, sel.Inputs)
	}
	p := &replanPreview{entries: entries, rows: slices.DeleteFunc(rows, func(r plan.Row) bool { return !r.Moves() })}
	return p, sel, p.moving(ctx, env)
}

func (m *mcpServer) previewReplan(ctx context.Context, req *mcp.CallToolRequest, in replanArgs) (mcpJob, error) {
	var entries []list.Entry
	id, args := "", []string{"replan"}
	whole := in == replanArgs{}
	if whole {
		var err error
		if entries, err = m.entries(ctx); err != nil {
			return mcpJob{}, err
		}
		if len(entries) == 0 {
			return mcpJob{}, &mcpError{Code: codeNotFound, Message: "the list is empty; give a performer or studio"}
		}
	} else {
		e, eid, err := m.chosen(ctx, in.Entry, in.Performer, in.Studio)
		if err != nil {
			return mcpJob{}, err
		}
		entries, id, args = []list.Entry{e}, eid, append(args, m.selecting(e, eid)...)
	}
	return m.changesJob(ctx, req, toolPreReplan, toolReplan, m.command(args...), func(ctx context.Context, j *job, r *changesResult) (any, error) {
		env, done, err := m.destinationEnv(ctx, j, false)
		if err != nil {
			return nil, err
		}
		defer done()
		p, sel, err := m.replanNow(ctx, j, env, entries, whole)
		if err != nil {
			return nil, err
		}
		r.head.Entry = id
		for _, e := range sel.Missing {
			if i := slices.IndexFunc(entries, func(x list.Entry) bool { return x.String() == e.String() }); i >= 0 {
				r.head.Missing = append(r.head.Missing, m.entryID(i, e))
			}
		}
		tainted := m.tainted(sel.Inputs)
		disk := files.NewListings(env.DstFS)
		var going []plan.Row
		for _, row := range p.rows {
			c := mcpChange{What: "rename", Scene: m.value(row.SceneID, mcpText), Size: bytesize.Format(row.Size), From: m.long(row.Src), To: m.long(row.Dst)}
			if tainted[row.SceneID] {
				c.To = hidden
			}
			for _, f := range p.files[row.Src][1:] {
				c.More = append(c.More, "with "+m.long(f))
			}
			// The rename itself checks again, and never overwrites.
			err := disk.Taken(ctx, row.Dst, row.Src)
			leaves := slices.ContainsFunc(p.rows, func(x plan.Row) bool { return strings.EqualFold(x.Src, row.Dst) })
			switch {
			case errors.Is(err, files.ErrExist) && !leaves:
				c.What = "name_taken"
			case err != nil && !errors.Is(err, files.ErrExist):
				return nil, err
			default:
				going = append(going, row)
			}
			r.add(c.What == "rename", c)
		}
		p.rows = going
		r.head.Also = []string{"the destination's media server scans the folders the files leave and go to, and folders left empty are removed", "a name that is taken is never overwritten"}
		r.head.Undo = "A finished rename is not undone; the report of this job names the old names. One cut off half way is reversed with " + toolPreUndo + "."
		return p, nil
	})
}

func (m *mcpServer) applyReplan(ctx context.Context, req *mcp.CallToolRequest, in applyArgs) (mcpJob, error) {
	return applying(ctx, m, req, toolReplan, in.Preview, in.Only, func(p *replanPreview) int { return len(p.rows) },
		func(ctx context.Context, j *job, p *replanPreview, wanted func(int) bool, out *mcpApplied) error {
			env, done, err := m.destinationEnv(ctx, j, true)
			if err != nil {
				return err
			}
			defer done()
			if err := m.openJournal(ctx, j, env, toolReplan, false); err != nil {
				return err
			}
			now, _, err := m.replanNow(ctx, j, env, p.entries, true)
			if err != nil {
				return errors.Join(err, env.Journal.Finish())
			}
			want := map[string]bool{}
			for i, r := range p.rows {
				want[r.Src] = wanted(i + 1)
			}
			todo := slices.DeleteFunc(slices.Clone(now.rows), func(r plan.Row) bool { return !want[r.Src] || !p.same(now, r) })
			before := make([]rename, len(todo))
			for i, r := range todo {
				before[i] = rename{From: r.Src, To: r.Dst}
			}
			if len(todo) > 0 {
				if out.Report, err = m.recorded(toolReplan, before); err != nil {
					return errors.Join(err, env.Journal.Finish())
				}
			}
			j.Progress("renaming", 0, 0)
			moved, err := steps.Rename(ctx, env, todo)
			for i, r := range p.rows {
				if !wanted(i + 1) {
					continue
				}
				has := func(rows []plan.Row) bool {
					return slices.ContainsFunc(rows, func(x plan.Row) bool { return x.Src == r.Src })
				}
				o := mcpOutcome{Row: i + 1, Scene: m.value(r.SceneID, mcpText), What: outChanged, Name: m.long(r.Src)}
				switch {
				case has(moved):
					o.What, o.Now = outDone, m.long(r.Dst)
				case has(todo) && ctx.Err() != nil:
					o.What = outNotReached
				case has(todo):
					o.What = outFailed
				}
				out.add(o)
			}
			return endJournal(ctx, env.Journal, err)
		})
}

// recorded is record with the path as the AI may see it.
func (m *mcpServer) recorded(tool string, before any) (string, error) {
	p, err := m.record(tool, before)
	return m.long(p), err
}

// flatten

func (m *mcpServer) previewFlatten(ctx context.Context, req *mcp.CallToolRequest, _ noArgs) (mcpJob, error) {
	return m.changesJob(ctx, req, toolPreFlatten, toolFlatten, m.command("flatten"), func(ctx context.Context, j *job, r *changesResult) (any, error) {
		all, err := m.flattenNow(ctx, j, nil)
		if err != nil {
			return nil, err
		}
		var going []meta.Change
		for _, c := range all {
			row := mcpChange{Name: m.long(c.Name)}
			switch c.Do {
			case meta.ChangeCreate:
				row.What, row.Why = "create_brand", "made when a studio of these rows moves under it"
			case meta.ChangeRelink:
				row.What, row.From, row.To = "change_parent", m.long(c.From), m.long(c.To)
				if c.To == "" {
					row.What = "remove_parent"
				}
			case meta.ChangeDelete:
				row.What, row.Why = "delete_studio", "it is left with no studio below it and nothing of its own"
			}
			if c.Do != meta.ChangeCreate {
				going = append(going, c)
			}
			r.add(c.Do != meta.ChangeCreate, row)
		}
		r.head.Also = []string{"this goes over all studios of the destination's media server, and touches no file", "a studio is deleted only when nothing is left in it; its picture and links go with it"}
		r.head.Undo = "There is no undo. The studios' former parents are written to a file on this computer first, to put them back by hand on the media server."
		return going, nil
	})
}

func (m *mcpServer) flattenNow(ctx context.Context, j *job, srv server.Server) ([]meta.Change, error) {
	if srv == nil {
		var err error
		j.Progress("asking the destination's media server", 0, 0)
		if srv, err = m.openServer(ctx, "destination", mcpDial); err != nil {
			return nil, err
		}
	}
	j.Progress("reading the studios", 0, 0)
	all, err := meta.PlanFlatten(ctx, srv, m.cfg.Layout.Brands, m.cfg.Layout.BrandStudios)
	if err != nil {
		return nil, &coded{code: codeServer, say: "the destination's studios cannot be read", err: err}
	}
	return all, nil
}

func (m *mcpServer) applyFlatten(ctx context.Context, req *mcp.CallToolRequest, in applyArgs) (mcpJob, error) {
	return applying(ctx, m, req, toolFlatten, in.Preview, in.Only, func(p []meta.Change) int { return len(p) },
		func(ctx context.Context, j *job, p []meta.Change, wanted func(int) bool, out *mcpApplied) error {
			srv, err := m.openServer(ctx, "destination", mcpDial)
			if err != nil {
				return err
			}
			return m.quietly(func() error {
				now, err := m.flattenNow(ctx, j, srv)
				if err != nil {
					return err
				}
				var want []meta.Change
				for i, c := range p {
					if wanted(i + 1) {
						want = append(want, c)
					}
				}
				todo := meta.Agreed(now, want)
				if len(todo) > 0 {
					if out.Report, err = m.recorded(toolFlatten, todo); err != nil {
						return err
					}
				}
				j.Progress("changing the studios", 0, 0)
				done, err := meta.CarryFlatten(ctx, srv, todo)
				has := func(cs []meta.Change, c meta.Change) bool {
					return slices.ContainsFunc(cs, func(x meta.Change) bool { return x.Do == c.Do && x.ID == c.ID && x.Name == c.Name })
				}
				for i, c := range p {
					if !wanted(i + 1) {
						continue
					}
					o := mcpOutcome{Row: i + 1, What: outChanged, Name: m.long(c.Name)}
					switch {
					case has(done, c):
						o.What = outDone
					case has(todo, c):
						// CarryFlatten stops at the first that fails.
						o.What = outNotReached
						if ctx.Err() == nil && len(done) < len(todo) && has(todo[len(done):len(done)+1], c) {
							o.What = outFailed
						}
					}
					out.add(o)
				}
				for _, c := range done {
					if c.Do == meta.ChangeCreate {
						out.Summary = append(out.Summary, "a missing brand was created")
					}
				}
				return err
			})
		})
}

// links

func (m *mcpServer) linksNow(ctx context.Context, env *steps.Env, agreed func(steps.LinkAct) bool) (*steps.LinkCounts, error) {
	return linksAgreed(ctx, env, m.cfg, agreed)
}

func (m *mcpServer) previewLinks(ctx context.Context, req *mcp.CallToolRequest, _ noArgs) (mcpJob, error) {
	if m.cfg.Extras.Links == "" {
		return mcpJob{}, &mcpError{Code: codeConfig, Message: "extras.links is not set, so there is no per-performer view"}
	}
	return m.changesJob(ctx, req, toolPreLinks, toolLinks, m.command("links", "--list"), func(ctx context.Context, j *job, r *changesResult) (any, error) {
		env, done, err := m.destinationEnv(ctx, j, false)
		if err != nil {
			return nil, err
		}
		defer done()
		c, err := m.linksNow(ctx, env, nil)
		if err != nil {
			return nil, err
		}
		for _, a := range c.Acts {
			r.add(true, mcpChange{What: a.Do + "_link", Name: m.long(a.Link), To: m.long(a.File)})
		}
		for _, l := range c.NotOurs {
			r.add(false, mcpChange{What: "name_taken", Name: m.long(l), Why: "a file that is not Apograph's has this name"})
		}
		for _, f := range c.Unreadable {
			r.add(false, mcpChange{What: "file_not_readable", Name: m.long(f), Why: "the media server lists it, but it cannot be read"})
		}
		r.head.Also = []string{"these are hard links in the folder of extras.links: no video is moved, changed or deleted, and only links Apograph made are touched"}
		r.head.Undo = "The view is rebuilt rather than undone: a later rebuild puts right what this one got wrong. One cut off half way blocks other runs until " + toolPreUndo + "."
		return c.Acts, nil
	})
}

func (m *mcpServer) applyLinks(ctx context.Context, req *mcp.CallToolRequest, in applyArgs) (mcpJob, error) {
	return applying(ctx, m, req, toolLinks, in.Preview, in.Only, func(p []steps.LinkAct) int { return len(p) },
		func(ctx context.Context, j *job, p []steps.LinkAct, wanted func(int) bool, out *mcpApplied) error {
			env, done, err := m.destinationEnv(ctx, j, true)
			if err != nil {
				return err
			}
			defer done()
			if err := m.openJournal(ctx, j, env, toolLinks, false); err != nil {
				return err
			}
			want := map[steps.LinkAct]bool{}
			for i, a := range p {
				want[a] = wanted(i + 1)
			}
			c, err := m.linksNow(ctx, env, func(a steps.LinkAct) bool { return want[a] })
			if c == nil {
				return endJournal(ctx, env.Journal, err)
			}
			tried, made := map[steps.LinkAct]bool{}, map[steps.LinkAct]bool{}
			for _, a := range c.Acts {
				tried[a] = true
			}
			for _, a := range c.Done {
				made[a] = true
			}
			for i, a := range p {
				if !wanted(i + 1) {
					continue
				}
				o := mcpOutcome{Row: i + 1, What: outChanged, Name: m.long(a.Link)}
				switch {
				case made[a]:
					o.What = outDone
				case ctx.Err() != nil:
					o.What = outNotReached
				case tried[a]:
					o.What = outFailed
				}
				out.add(o)
			}
			return endJournal(ctx, env.Journal, err)
		})
}

// unmatch

type unmatchArgs struct {
	Scenes []string `json:"scenes" jsonschema:"the scenes' ids on the destination's media server, at most 50"`
}

const mcpScenes = 50

func (m *mcpServer) previewUnmatch(ctx context.Context, req *mcp.CallToolRequest, in unmatchArgs) (mcpJob, error) {
	if len(in.Scenes) == 0 || len(in.Scenes) > mcpScenes {
		return mcpJob{}, mcpInvalid("scenes: give 1 to %d ids", mcpScenes)
	}
	args := []string{"unmatch"}
	for i, id := range in.Scenes {
		if !plainID(id) {
			return mcpJob{}, mcpInvalid("scenes: an id is a number from the destination's media server")
		}
		if slices.Contains(in.Scenes[:i], id) {
			return mcpJob{}, mcpInvalid("scenes: an id is there twice")
		}
		args = append(args, id)
	}
	return m.changesJob(ctx, req, toolPreUnmatch, toolUnmatch, m.command(args...), func(ctx context.Context, j *job, r *changesResult) (any, error) {
		j.Progress("asking the destination's media server", 0, 0)
		srv, err := m.openServer(ctx, "destination", mcpDial)
		if err != nil {
			return nil, err
		}
		scenes, err := scenesToClear(ctx, srv, in.Scenes)
		if errors.Is(err, server.ErrNotFound) {
			return nil, err
		}
		if err != nil {
			return nil, &coded{code: codeServer, say: "the scenes cannot be read from the destination's media server", err: err}
		}
		for _, sc := range scenes {
			c := mcpChange{What: "clear_scene", Scene: m.value(sc.ID, mcpText), Name: m.long(sc.Title)}
			for _, l := range clearing(sc) {
				what, _, _ := strings.Cut(l, ":")
				c.Holds = append(c.Holds, what)
				// Long, for the details: they are about to be lost.
				c.More = append(c.More, m.value(l, 10*mcpText))
			}
			r.add(true, c)
		}
		r.head.Also = []string{"the performers, studios and tags of these scenes are deleted when nothing else uses them", "the files stay where they are, under the names they have"}
		r.head.Undo = "There is no undo. What the scenes held is written to a file on this computer first; identifying them again on the media server is the way back."
		return scenes, nil
	})
}

var aPlainID = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z-]*$`)

func plainID(id string) bool {
	return len(id) <= 40 && aPlainID.MatchString(id)
}

func (m *mcpServer) applyUnmatch(ctx context.Context, req *mcp.CallToolRequest, in applyArgs) (mcpJob, error) {
	return applying(ctx, m, req, toolUnmatch, in.Preview, in.Only, func(p []server.Scene) int { return len(p) },
		func(ctx context.Context, j *job, p []server.Scene, wanted func(int) bool, out *mcpApplied) error {
			srv, err := m.openServer(ctx, "destination", mcpDial)
			if err != nil {
				return err
			}
			return m.quietly(func() error {
				var want []server.Scene
				for i, sc := range p {
					if wanted(i + 1) {
						want = append(want, sc)
					}
				}
				if out.Report, err = m.recorded(toolUnmatch, want); err != nil {
					return err
				}
				var errs []error
				for i, sc := range p {
					if !wanted(i + 1) {
						continue
					}
					j.Progress("clearing scenes", out.Done, len(want))
					o := mcpOutcome{Row: i + 1, Scene: m.value(sc.ID, mcpText), What: outNotReached, Name: m.long(sc.Title)}
					if ctx.Err() == nil {
						var removed []string
						now, err := srv.SceneByID(ctx, sc.ID)
						switch {
						case errors.Is(err, server.ErrNotFound), err == nil && !reflect.DeepEqual(now, sc):
							o.What, err = outChanged, nil
						case err == nil:
							removed, err = srv.Unmatch(ctx, sc.ID)
							o.What = outDone
						}
						if err != nil {
							o.What, o.Why = outFailed, m.cause(err)
							errs = append(errs, err)
						}
						if len(removed) > 0 {
							out.Summary = append(out.Summary, fmt.Sprintf("row %d: %d performers, studios and tags left with nothing were deleted", i+1, len(removed)))
							o.Why = strings.TrimSpace(o.Why + " deleted: " + m.value(strings.Join(removed, ", "), 2*mcpText))
						}
					}
					out.add(o)
				}
				return errors.Join(append(errs, ctx.Err())...)
			})
		})
}

// undo

type undoPreview struct {
	path string
	sum  [sha256.Size]byte
	rep  undoReport
}

func (m *mcpServer) undoer(j *job, change bool) undoing {
	return undoing{
		cfg: m.cfg,
		host: func(ctx context.Context, side string, s config.SSH) (files.FS, error) {
			if change {
				return m.changing(ctx, side, s)
			}
			return m.onlyLook(ctx, j, side, s)
		},
		server: func(ctx context.Context) (server.Server, error) { return m.openServer(ctx, "destination", mcpDial) },
	}
}

var undoWhat = map[journal.Op]string{
	journal.OpMove: "move_back", journal.OpLink: "remove_link", journal.OpWrite: "remove_written_file", journal.OpCopy: "remove_copy",
}

// undoWhats says what a step does; most of its words come from the journal.
func undoWhats(s undoStepJS) string {
	switch {
	case s.Error != "":
		return "cannot_be_reversed"
	case strings.HasPrefix(s.Action, "nothing to do"):
		return "nothing_to_do"
	}
	return cmp.Or(undoWhat[s.Op], "reverse")
}

func (m *mcpServer) previewUndo(ctx context.Context, req *mcp.CallToolRequest, _ noArgs) (mcpJob, error) {
	return m.changesJob(ctx, req, toolPreUndo, toolUndo, m.command("undo"), func(ctx context.Context, j *job, r *changesResult) (any, error) {
		r.head.Undo = "An undo cut off half way is taken up again by the next one."
		left, err := journal.Unfinished(m.cfg.Journal)
		if err != nil || len(left) == 0 {
			r.head.Also = []string{"no run is unfinished. A finished run is not undone here: " + toolPreRestore + " puts back what it quarantined"}
			return nil, err
		}
		// Held only to tell a run going on from one that was cut off.
		lock, err := journal.Lock(m.cfg.Journal)
		if err != nil {
			return nil, m.changeFailed(err)
		}
		_ = lock.Close()
		p := &undoPreview{path: left[len(left)-1]}
		if p.sum, err = sumOf(p.path); err != nil {
			return nil, err
		}
		var undoErr error
		if p.rep, undoErr = m.undoer(j, false).undo(ctx, p.path, false); p.rep.Journal == "" {
			return nil, undoErr
		}
		for _, s := range p.rep.Steps {
			what := undoWhats(s)
			r.add(what != "nothing_to_do" && s.Error == "", mcpChange{What: what, Side: s.Side, From: m.long(s.To), To: m.long(s.From), Why: m.text(s.Error, mcpText)})
		}
		r.head.Also = []string{
			"it is all or nothing, the newest change first: only is not taken",
			"files moved back are scanned by the destination's media server; metadata, studios and tags the run wrote there stay",
		}
		if len(left) > 1 {
			r.head.Also = append(r.head.Also, fmt.Sprintf("%d runs are unfinished; this is the newest, and the next is previewed once it is undone", len(left)))
		}
		if undoErr != nil {
			r.head.Blocked = "a step cannot be reversed as things are on disk; the last row says which. Once the person has put that right, preview again"
		} else if r.head.Total == 0 {
			// Nothing to reverse, but the journal still blocks every run.
			r.head.Total = 1
			r.head.Also = append(r.head.Also, "no file has to go back; the undo only clears the record of the run, which lets others start")
		}
		return p, nil
	})
}

func sumOf(p string) (sum [sha256.Size]byte, err error) {
	b, err := os.ReadFile(p)
	return sha256.Sum256(b), err
}

func (m *mcpServer) applyUndo(ctx context.Context, req *mcp.CallToolRequest, in undoArgs) (mcpJob, error) {
	return applying(ctx, m, req, toolUndo, in.Preview, nil, func(*undoPreview) int { return 0 },
		func(ctx context.Context, j *job, p *undoPreview, _ func(int) bool, out *mcpApplied) error {
			changed := &mcpError{Code: codeChanged, Message: "the files or the run's journal are not as the preview showed them; nothing was done. Make a new preview and show it to the person"}
			lock, err := journal.Lock(m.cfg.Journal)
			if err != nil {
				return err
			}
			defer func() { _ = lock.Close() }()
			if sum, err := sumOf(p.path); err != nil || sum != p.sum {
				return changed
			}
			j.Progress("checking the files again", 0, 0)
			now, err := m.undoer(j, false).undo(ctx, p.path, false)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if now.Journal == "" {
				return err
			}
			if err != nil || !slices.Equal(now.Steps, p.rep.Steps) {
				return changed
			}
			j.Progress("moving files back", 0, len(p.rep.Steps))
			rep, err := m.undoer(j, true).undo(ctx, p.path, true)
			n := 0
			for i, s := range p.rep.Steps {
				if undoWhats(s) == "nothing_to_do" {
					continue
				}
				n++
				o := mcpOutcome{Row: n, What: outNotReached, Name: m.long(cmp.Or(s.From, s.To))}
				if i < len(rep.Steps) {
					o.What = outDone
					if e := rep.Steps[i].Error; e != "" {
						o.What, o.Why = outFailed, m.text(e, mcpText)
					}
				}
				out.add(o)
			}
			_, gone := os.Stat(p.path)
			out.NeedsUndo = gone == nil
			if rep.unscanned != nil {
				out.ErrorCount, out.Errors = 1, m.texts([]string{rep.unscanned.Error()})
				out.Summary = append(out.Summary, "the destination's media server was not told of the files that came back: the person should have it scan before the next run")
			}
			return err
		})
}

// restore

type restoreArgs struct {
	Side string `json:"side" jsonschema:"source: originals a run moved aside. destination: files a better encode replaced"`
	Day  string `json:"day" jsonschema:"the day's folder as show_quarantine gives it"`
	Path string `json:"path,omitempty" jsonschema:"only this file or folder: the whole path it had on its host"`
}

type restorePreview struct {
	q      quarantine
	dayDir string
	from   string
	rs     []steps.Restoring
}

func (m *mcpServer) previewRestore(ctx context.Context, req *mcp.CallToolRequest, in restoreArgs) (mcpJob, error) {
	if in.Side != "source" && in.Side != "destination" {
		return mcpJob{}, mcpInvalid("side must be source or destination")
	}
	if _, err := steps.ParseDay(in.Day); err != nil {
		return mcpJob{}, mcpInvalid("day must be one that %s gives, such as 2026-12-20", toolQuarantine)
	}
	if in.Path != "" && !strings.HasPrefix(in.Path, "/") {
		return mcpJob{}, mcpInvalid("path must be the whole path the file had on its host")
	}
	if len(in.Path) > 4096 || strings.ContainsRune(in.Path, 0) {
		return mcpJob{}, mcpInvalid("path is no path")
	}
	i := slices.IndexFunc(quarantines(m.cfg), func(q quarantine) bool { return q.side == in.Side })
	if i < 0 {
		return mcpJob{}, &mcpError{Code: codeConfig, Message: "the config sets no quarantine folder on that side"}
	}
	p := &restorePreview{q: quarantines(m.cfg)[i]}
	p.dayDir = steps.QuarantineDay(p.q.dir, in.Day)
	p.from = p.dayDir
	args := []string{"quarantine", "restore", in.Day}
	if in.Path != "" {
		p.from = steps.QuarantinePath(p.q.dir, in.Day, in.Path)
		w := shellWord(path.Clean(in.Path))
		if !m.showNames || w == "" || m.scrub.value(w) != w {
			w = "PATH"
		}
		args = append(args, w)
	}
	if in.Side == "destination" {
		args = append(args, "--destination")
	}
	return m.changesJob(ctx, req, toolPreRestore, toolRestore, m.command(args...), func(ctx context.Context, j *job, r *changesResult) (any, error) {
		fs, err := m.onlyLook(ctx, j, p.q.side, p.q.ssh)
		if err != nil {
			return nil, err
		}
		all, err := steps.PlanRestore(ctx, fs, p.dayDir, p.from)
		if errors.Is(err, files.ErrNotExist) {
			return nil, &mcpError{Code: codeNotFound, Message: "the quarantine of that side has nothing there; " + toolQuarantine + " gives its days"}
		}
		if err != nil {
			return nil, err
		}
		for _, x := range all {
			c := mcpChange{What: "put_back", Side: p.q.side, Size: bytesize.Format(x.Size), From: m.long(x.From), To: m.long(x.To), Scene: m.value(x.Rejoins(), mcpText)}
			if x.Problem != "" {
				c.What, c.Why = "name_taken", m.text(x.Problem, mcpText)
			} else {
				p.rs = append(p.rs, x)
			}
			r.add(x.Problem == "", c)
		}
		r.head.Also = []string{"that side's media server scans the folders the files go back to", "a name that is taken is never overwritten"}
		if p.q.side == "source" {
			r.head.Also = append(r.head.Also, "the copy on the destination stays; runs leave a restored original alone until `apograph quarantine release` names it")
		} else {
			r.head.Also = append(r.head.Also, "the encode that replaced the file stays as well; a file with a scene id is put back on that scene")
		}
		r.head.Undo = "A finished restore is not undone. One cut off half way is reversed with " + toolPreUndo + "."
		return p, nil
	})
}

func (m *mcpServer) applyRestore(ctx context.Context, req *mcp.CallToolRequest, in applyArgs) (mcpJob, error) {
	return applying(ctx, m, req, toolRestore, in.Preview, in.Only, func(p *restorePreview) int { return len(p.rs) },
		func(ctx context.Context, j *job, p *restorePreview, wanted func(int) bool, out *mcpApplied) error {
			env, closeAll, err := m.changingEnv(ctx, j)
			if err != nil {
				return err
			}
			defer closeAll()
			if err := m.openJournal(ctx, j, env, toolRestore, p.q.side == "source"); err != nil {
				return err
			}
			finish := env.Journal.Finish
			view, err := p.q.view(env)
			if err != nil {
				return errors.Join(err, finish())
			}
			j.Progress("checking the files again", 0, 0)
			now, err := steps.PlanRestore(ctx, view.SrcFS, p.dayDir, p.from)
			if errors.Is(err, files.ErrNotExist) {
				now, err = nil, nil
			}
			if err != nil {
				return errors.Join(err, finish())
			}
			todo := slices.DeleteFunc(now, func(x steps.Restoring) bool {
				i := slices.IndexFunc(p.rs, func(was steps.Restoring) bool { return was.Same(x) })
				return i < 0 || !wanted(i+1)
			})
			j.Progress("moving files back", 0, 0)
			_, err = carryRestore(ctx, view, p.q.side, p.dayDir, todo)
			for i, was := range p.rs {
				if !wanted(i + 1) {
					continue
				}
				o := mcpOutcome{Row: i + 1, What: outChanged, Name: m.long(was.To)}
				if k := slices.IndexFunc(todo, func(x steps.Restoring) bool { return x.From == was.From }); k >= 0 {
					switch {
					case todo[k].Restored():
						o.What = outDone
					case ctx.Err() != nil:
						o.What = outNotReached
					default:
						o.What = outFailed
					}
				}
				out.add(o)
			}
			return err
		})
}

// list_add

type listAddArgs struct {
	Performer string `json:"performer,omitempty" jsonschema:"a performer's name just as the source's media server has it; give this or studio"`
	Studio    string `json:"studio,omitempty" jsonschema:"a studio's name just as the source's media server has it"`
	Fallback  string `json:"fallback,omitempty" jsonschema:"the top folder for scenes without a studio; the name itself when left out"`
}

type mcpAdded struct {
	Added bool   `json:"added" jsonschema:"false: it was on the list already, and nothing changed"`
	Entry string `json:"entry" names:"none" jsonschema:"its id, for the other tools"`
	Total int    `json:"total" jsonschema:"entries on the list now"`
	Name  string `json:"name,omitempty" names:"hide"`
	Note  string `json:"note" names:"none"`
}

func (m *mcpServer) listAdd(ctx context.Context, _ *mcp.CallToolRequest, in listAddArgs) (mcpAdded, error) {
	if (in.Performer == "") == (in.Studio == "") {
		return mcpAdded{}, mcpInvalid("give either performer or studio")
	}
	for _, s := range []string{in.Performer, in.Studio, in.Fallback} {
		if len(s) > mcpText || strings.TrimSpace(s) != s || visible.Text(s) != s {
			return mcpAdded{}, mcpInvalid("a name is too long, starts or ends with a space, or has characters that cannot be seen")
		}
	}
	if m.cfg.List == "" {
		return mcpAdded{}, &mcpError{Code: codeConfig, Message: "the config sets no list file"}
	}
	e := list.Entry{Performer: in.Performer, Studio: in.Studio, Fallback: in.Fallback}
	out := mcpAdded{Name: m.value(e.Name(), mcpText)}
	_, err := alone(ctx, m, "list", min(m.wait, mcpDial), func(context.Context) (none struct{}, err error) {
		added, err := list.Add(m.cfg.List, []list.Entry{e})
		if err != nil {
			return none, err
		}
		all, err := list.Load(m.cfg.List)
		if err != nil {
			return none, err
		}
		i := slices.IndexFunc(all, func(x list.Entry) bool { return x.Kind() == e.Kind() && plan.Fold(x.Name()) == plan.Fold(e.Name()) })
		if i < 0 {
			return none, errors.New("the entry is not there after it was added")
		}
		out.Added, out.Total, out.Entry = len(added) > 0, len(all), m.entryID(i, all[i])
		return none, nil
	}, nil)
	if err != nil {
		return mcpAdded{}, &coded{code: codeList, say: "the list cannot be read or written", err: err}
	}
	out.Note = "whether the source knows the name shows in " + m.asksPreview() + ". To take an entry off, the person deletes it from the list file"
	if !out.Added {
		out.Note = "it is on the list already, and was left as it is, its fallback included"
	}
	return out, nil
}

// then ends a preview's description.
func (m *mcpServer) then(apply string) string {
	const looks = " Changes nothing. Show the person what it says; "
	if m.may(apply) {
		return looks + apply + " carries it out once they agree."
	}
	return looks + "it names the command that carries it out."
}

// addChangeTools registers the previews, which only look, and the tools the
// person allowed.
func (m *mcpServer) addChangeTools(s *mcp.Server, checks map[string]func(json.RawMessage) error) {
	addMCPTool(s, m, checks, toolPreSync, "Preview a sync", true,
		"What `apograph sync` would do for the whole list: like preview_run, for every entry at once, so it takes longer."+m.then(toolRun), m.previewSync)
	addMCPTool(s, m, checks, toolPreReplan, "Preview renames", true,
		"Which files already on the destination `apograph replan` would rename, by the metadata they have there now: for one entry, performer or studio, or the whole list."+m.then(toolReplan), m.previewReplan)
	addMCPTool(s, m, checks, toolPreFlatten, "Preview flattening studios", true,
		"Which studios of the destination's media server `apograph flatten` would take off their parent, put under a brand, or delete as empty."+m.then(toolFlatten), m.previewFlatten)
	addMCPTool(s, m, checks, toolPreLinks, "Preview the performer view", true,
		"Which hard links `apograph links` would make, re-point or remove in the per-performer view."+m.then(toolLinks), m.previewLinks)
	addMCPTool(s, m, checks, toolPreUnmatch, "Preview clearing a wrong match", true,
		"What the metadata of these destination scenes is, all of which `apograph unmatch` would clear."+m.then(toolUnmatch), m.previewUnmatch)
	addMCPTool(s, m, checks, toolPreUndo, "Preview an undo", true,
		"How `apograph undo` would reverse a run that was cut off. Only unfinished runs can be undone."+m.then(toolUndo), m.previewUndo)
	addMCPTool(s, m, checks, toolPreRestore, "Preview a restore", true,
		"Which files of one quarantine day would go back to where they were, and which cannot."+m.then(toolRestore), m.previewRestore)

	change := func(title string, deletes, again, network bool) mcp.ToolAnnotations {
		return mcp.ToolAnnotations{Title: title, DestructiveHint: &deletes, IdempotentHint: again, OpenWorldHint: &network}
	}
	const agreed = " Takes the preview_id of a preview the person has seen and said yes to; nothing else counts as a yes. Does just what that preview showed: what has changed since is skipped and reported. "
	if m.may(toolListAdd) {
		register(s, m, checks, toolListAdd, "Put one performer or studio on the list that `apograph sync` works through. Moves nothing. Only for names the person asked for.",
			change("Add to the list", false, true, false), m.listAdd)
	}
	if m.may(toolRun) {
		register(s, m, checks, toolRun, "Carry out a preview_run or preview_sync: copy the files over, and in move mode put the verified originals in quarantine."+agreed+
			"Can take hours. Goes on in the background; closing the app cuts it off, so tell the person to keep it open.", change("Carry out a run", true, false, true), m.applyRun)
	}
	if m.may(toolUndo) {
		register(s, m, checks, toolUndo, "Carry out a preview_undo, all of it: put back what an interrupted run moved."+strings.Replace(agreed, "what has changed since is skipped and reported", "if anything has changed since, it does nothing", 1)+
			"Goes on in the background.", change("Undo an interrupted run", true, false, true), m.applyUndo)
	}
	if m.may(toolReplan) {
		register(s, m, checks, toolReplan, "Carry out a preview_replan: rename files on the destination."+agreed+"Goes on in the background.", change("Rename files", true, false, true), m.applyReplan)
	}
	if m.may(toolFlatten) {
		register(s, m, checks, toolFlatten, "Carry out a preview_flatten on the destination's media server. Deletes studios left empty, and has no undo."+agreed, change("Flatten studios", true, false, true), m.applyFlatten)
	}
	if m.may(toolLinks) {
		register(s, m, checks, toolLinks, "Carry out a preview_links: make, re-point and remove hard links in the per-performer view."+agreed, change("Rebuild the performer view", true, false, true), m.applyLinks)
	}
	if m.may(toolUnmatch) {
		register(s, m, checks, toolUnmatch, "Carry out a preview_unmatch: clear the metadata of scenes on the destination. Has no undo."+agreed, change("Clear a wrong match", true, false, true), m.applyUnmatch)
	}
	if m.may(toolRestore) {
		register(s, m, checks, toolRestore, "Carry out a preview_restore: move files out of quarantine to where they were."+agreed+"Goes on in the background.", change("Restore from quarantine", true, false, true), m.applyRestore)
	}
}
