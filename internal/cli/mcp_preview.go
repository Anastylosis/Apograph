package cli

import (
	"cmp"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/steps"
	"github.com/Anastylosis/shared/bytesize"
	"github.com/Anastylosis/shared/previews"
)

type previewArgs struct {
	Entry     string `json:"entry,omitempty" jsonschema:"an entry's id from show_list; give this, performer or studio"`
	Performer string `json:"performer,omitempty" jsonschema:"a performer's name as the source's media server has it"`
	Studio    string `json:"studio,omitempty" jsonschema:"a studio's name as the source's media server has it; its sub-studios are included"`
}

// What happens to a file, in the order the answer lists them.
const (
	comingAsk      = "needs_decision"
	comingTaken    = "name_taken"
	comingStays    = "stays"
	comingRenamed  = "renamed_there"
	comingHeld     = "held_there"
	comingReplaces = "replaces"
	comingComes    = "comes"
	comingKept     = "other_kept"
	comingThere    = "already_there"
	comingPhotos   = "photo_set"
)

var comingOrder = []string{comingAsk, comingTaken, comingStays, comingRenamed, comingHeld, comingReplaces, comingComes, comingPhotos, comingKept, comingThere}

type mcpPreview struct {
	mcpNext
	Total    int      `json:"rows_to_carry_out" jsonschema:"rows with a number; the others are left alone"`
	Entry    string   `json:"entry,omitempty" names:"none"`
	Missing  []string `json:"not_on_source,omitempty" names:"none" jsonschema:"entries of the list the source has nothing under"`
	Mode     string   `json:"mode" names:"none" jsonschema:"move: originals go to quarantine once verified. copy: they stay"`
	Scenes   int      `json:"scenes"`
	Bring    int      `json:"files_to_bring"`
	Size     string   `json:"size_to_copy" names:"none" jsonschema:"photo sets included"`
	Present  int      `json:"already_there"`
	Excluded int      `json:"left_out_by_config,omitempty"`
	Restored int      `json:"left_alone_since_restored,omitempty"`
	Gone     int      `json:"gone_from_source_disk,omitempty" jsonschema:"files the source's media server still lists, but that are not on its disk, such as originals in quarantine; they have no row. A clean on that server drops them"`
	Free     string   `json:"staging_free,omitempty" names:"none"`
	NoRoom   bool     `json:"not_enough_space,omitempty" jsonschema:"a run would refuse to start"`
	// In move mode.
	Quarantine int `json:"originals_to_quarantine" jsonschema:"at most: each is verified first"`
	Stay       int `json:"originals_that_stay" jsonschema:"not verified on the destination, which may lack them"`

	Photos *mcpPhotos  `json:"photo_sets,omitempty"`
	Rows   []mcpComing `json:"rows" jsonschema:"every file something happens to or that needs a look, those first"`
}

type mcpPhotos struct {
	Bring   int `json:"to_bring"`
	Present int `json:"already_there"`
	Taken   int `json:"name_taken,omitempty"`
}

type mcpComing struct {
	Row   int      `json:"row,omitempty" jsonschema:"its number for apply_run's only; none when nothing would be done"`
	Scene string   `json:"scene,omitempty" names:"none" jsonschema:"the scene's id on the source's media server"`
	What  string   `json:"what" names:"none" jsonschema:"needs_decision: the destination has or gets another encode of the scene, and the person must choose, or a choice in the config cannot be carried out. name_taken: skipped, another file has its name. stays: the original stays, as its copy on the destination cannot be verified. renamed_there: the destination's server does not know the file's present name yet. held_there: the destination's copy is one the config ignores. replaces: it takes the place of a worse encode. comes: it is brought over. photo_set: it is brought over, and its original stays. other_kept: the destination's encode is kept instead. already_there: the destination has it. In move mode the original of every numbered row but photo sets goes to quarantine"`
	From  string   `json:"from,omitempty" names:"hide"`
	To    string   `json:"to,omitempty" names:"hide" jsonschema:"where it goes, or is, on the destination"`
	Old   string   `json:"replaced_file,omitempty" names:"hide" jsonschema:"the destination's file that goes to the destination's quarantine"`
	Size  string   `json:"size,omitempty" names:"none"`
	Subs  int      `json:"subtitles,omitempty" jsonschema:"subtitle files that go with it"`
	With  []string `json:"subtitle_files,omitempty" names:"hide"`
	Why   string   `json:"why,omitempty" names:"hide"`
}

type previewResult struct {
	head mcpPreview
	rows []mcpComing
}

func (r *previewResult) part(offset int, room *int) (*mcpPreview, int) {
	out, next := r.head, 0
	out.Rows, next = previews.Part(r.rows, offset, mcpRows, room)
	return &out, next
}

func (m *mcpServer) preview(ctx context.Context, req *mcp.CallToolRequest, in previewArgs) (mcpJob, error) {
	e, id, err := m.chosen(ctx, in.Entry, in.Performer, in.Studio)
	if err != nil {
		return mcpJob{}, err
	}
	command := m.command(append([]string{"run"}, m.selecting(e, id)...)...)
	return m.previewing(ctx, req, toolPreview, id, &runPreview{entries: []list.Entry{e}}, command)
}

func (m *mcpServer) previewSync(ctx context.Context, req *mcp.CallToolRequest, _ noArgs) (mcpJob, error) {
	all, err := m.entries(ctx)
	if err != nil {
		return mcpJob{}, err
	}
	if len(all) == 0 {
		return mcpJob{}, &mcpError{Code: codeNotFound, Message: "the list is empty, so a sync has nothing to do; `apograph list add` puts names on it"}
	}
	return m.previewing(ctx, req, toolPreSync, "", &runPreview{entries: all, sync: true}, m.command("sync"))
}

func (m *mcpServer) previewing(ctx context.Context, req *mcp.CallToolRequest, tool, id string, r *runPreview, command string) (mcpJob, error) {
	return m.start(ctx, req, tool, nil, func(ctx context.Context, j *job) (any, error) {
		p, err := m.makePreview(ctx, j, r)
		if err != nil {
			return nil, err
		}
		p.head.Entry = id
		why := ""
		if p.head.NoRoom {
			why = "the staging folder has too little free space for the copy"
		}
		also, undo := p.head.Also, p.head.Undo
		p.head.mcpNext = m.offer(toolRun, r, len(r.files), command).blocked(why)
		p.head.Also, p.head.Undo = also, undo
		return p, nil
	})
}

// makePreview is the dry run of `apograph run` or sync, on hosts that refuse
// to change anything. It completes r.
func (m *mcpServer) makePreview(ctx context.Context, j *job, r *runPreview) (*previewResult, error) {
	env, err := newEnv(m.cfg)
	if err == nil && m.cfg.Mode == modeMove && m.cfg.Quarantine.Dir == "" {
		err = errors.New("move mode needs quarantine.dir")
	}
	if err != nil {
		return nil, &coded{code: codeConfig, say: "the config lacks something a run needs", err: err}
	}
	if env.Durations, err = m.durations(ctx, j); err != nil {
		return nil, err
	}
	j.Progress("connecting", 0, 0)
	src, err := m.openServer(ctx, "source", mcpDial)
	if err != nil {
		return nil, err
	}
	dst, err := m.openServer(ctx, "destination", mcpDial)
	if err != nil {
		return nil, err
	}
	there := &askedServer{Server: dst, j: j}
	env.Src, env.Dst = src, there
	srcFS, err := m.onlyLook(ctx, j, "source", m.cfg.Source.SSH)
	if err != nil {
		return nil, err
	}
	dstFS, err := m.onlyLook(ctx, j, "destination", m.cfg.Destination.SSH)
	if err != nil {
		return nil, err
	}
	env.SrcFS, env.DstFS = srcFS, dstFS

	const reading = "reading scenes from the source"
	j.Progress(reading, 0, 0)
	picked, err := selectEntries(server.WithSteps(ctx, func(done, total int) { j.Progress(reading, done, total) }), src, r.entries, r.sync, nil)
	if err != nil {
		if errors.Is(err, server.ErrNotFound) {
			return nil, err
		}
		return nil, &coded{code: codeServer, say: "reading from the source's media server failed", err: err}
	}
	failed := func(err error) error { return m.planFailed(ctx, "the preview cannot be made", err, picked.Inputs) }
	j.Progress("comparing with the destination", 0, 0)
	sel, err := steps.Select(ctx, env, picked.Inputs)
	if err != nil {
		return nil, failed(err)
	}
	rep := runReport{}
	if rep.Photos, err = planPhotos(ctx, env, m.cfg, r.entries, &rep); err != nil {
		return nil, failed(err)
	}
	if rep.Free, err = env.DstFS.FreeSpace(ctx, env.Staging); err != nil {
		rep.Free = -1
	}
	if rep.Move, err = planMove(ctx, env, m.cfg, m.cfg.Mode, picked, sel); err != nil {
		return nil, failed(err)
	}
	if r.agreed, err = newAgreement(ctx, env, sel, rep.Photos, rep.Move); err != nil {
		return nil, failed(err)
	}
	if err := errors.Join(ctx.Err(), srcFS.lost(), dstFS.lost(), there.lost()); err != nil {
		return nil, err
	}
	return m.previewed(env, picked, sel, &rep, r), nil
}

// comings collects the rows of a preview.
type comings struct {
	m       *mcpServer
	root    string
	scenes  map[string]string // by file
	sizes   map[string]int64
	tainted map[string]bool // by scene
	rows    []coming
	listed  map[string]bool
}

type coming struct {
	mcpComing
	src string
}

// comingRow is a row before it is made fit for the AI.
type comingRow struct {
	what, from, to, why string
	old                 string   // the file it replaces
	subs                []string // that go with it
}

func (c *comings) add(r comingRow) {
	m := c.m
	c.listed[r.from] = true
	row := mcpComing{Scene: m.value(c.scenes[r.from], mcpText), What: r.what, Subs: len(r.subs)}
	if n := c.sizes[r.from]; n > 0 {
		row.Size = bytesize.Format(n)
	}
	if m.showNames {
		if c.tainted[c.scenes[r.from]] {
			r.to, r.why = hidden, ""
		}
		if r.old != "" {
			row.Old = m.value(r.old, 2*mcpText)
		}
		for _, s := range r.subs {
			row.With = append(row.With, m.value(s, 2*mcpText))
		}
		row.From, row.To, row.Why = m.value(r.from, 2*mcpText), m.value(strings.TrimPrefix(r.to, c.root+"/"), 2*mcpText), m.text(r.why, 2*mcpText)
	}
	c.rows = append(c.rows, coming{row, r.from})
}

func (m *mcpServer) previewed(env *steps.Env, picked *picked, sel *steps.Selection, rep *runReport, r *runPreview) *previewResult {
	rows := &comings{m: m, root: strings.TrimSuffix(m.cfg.Layout.DestRoot, "/"), scenes: map[string]string{}, sizes: map[string]int64{},
		tainted: m.tainted(picked.Inputs), listed: map[string]bool{}}
	for _, in := range picked.Inputs {
		for _, f := range in.Scene.Files {
			p := env.SrcPaths.ToHost(f.Path)
			rows.scenes[p], rows.sizes[p] = in.Scene.ID, f.Size
		}
	}
	out := &previewResult{head: mcpPreview{Mode: m.cfg.Mode, Scenes: sel.Scenes, Present: len(sel.Present), Excluded: len(sel.Excluded), Restored: len(sel.Restored), Gone: sel.Gone}}
	h := &out.head
	h.Also, h.Undo = m.runAlso(sel, rep), runUndo
	for _, e := range picked.Missing {
		if i := slices.IndexFunc(r.entries, func(x list.Entry) bool { return x.String() == e.String() }); i >= 0 {
			h.Missing = append(h.Missing, m.entryID(i, e))
		}
	}
	for _, it := range sel.Items {
		row := comingRow{what: comingComes, from: it.Src, to: it.Dst, why: it.Conflict, subs: originals(it)[1:]}
		switch {
		case it.Conflict != "":
			row.what = comingTaken
		case it.Replaces != nil:
			row.what, row.why, row.old = comingReplaces, it.Replaces.Why, it.Replaces.Destination.Path
		}
		if row.what != comingTaken {
			h.Bring++
		}
		rows.add(row)
	}
	rows.asides(sel, rep.Move.Checks)
	for _, c := range rep.Move.Checks {
		if c.Verified() {
			h.Quarantine++
		} else {
			h.Stay++
		}
	}
	h.Quarantine += rep.Move.AfterCopy
	h.Photos = rows.photos(rep.Photos)

	slices.SortStableFunc(rows.rows, func(a, b coming) int {
		return slices.Index(comingOrder, a.What) - slices.Index(comingOrder, b.What)
	})
	for _, row := range rows.rows {
		if row.What != comingAsk && r.agreed.has(row.src) {
			r.files = append(r.files, row.src)
			r.scenes = append(r.scenes, row.Scene)
			row.Row = len(r.files)
		}
		out.rows = append(out.rows, row.mcpComing)
	}
	h.Total = len(r.files)

	need := sel.Bytes() + rep.Photos.Bytes()
	h.Size = bytesize.Format(need)
	if rep.Free >= 0 {
		h.Free, h.NoRoom = bytesize.Format(rep.Free), rep.Free < need
	}
	return out
}

// asides adds the files that are not copied: those the destination has, in
// this encode or another.
func (c *comings) asides(sel *steps.Selection, checks []steps.Check) {
	by := map[string]steps.Check{}
	for _, k := range checks {
		by[k.Src] = k
	}
	// behind are subtitles that stay when their video goes.
	behind := func(why string, k steps.Check) string {
		if len(k.Left) == 0 {
			return why
		}
		return strings.TrimPrefix(why+"; stay behind: "+strings.Join(k.Left, ", "), "; ")
	}
	for _, s := range sel.Same {
		k, checked := by[s.Source.Path]
		switch {
		case undecided(s):
			c.add(comingRow{what: comingAsk, from: s.Source.Path, to: s.Destination.Path, why: cmp.Or(s.Problem, s.Why)})
		case !checked || k.Verified():
			c.add(comingRow{what: comingKept, from: s.Source.Path, to: s.Destination.Path, why: behind(s.Why, k), subs: slices.Concat(k.Sidecars, k.Bring)})
		}
	}
	for _, r := range sel.Renamed {
		c.add(comingRow{what: comingRenamed, from: r.Source, to: r.OnDisk})
	}
	for _, x := range sel.Held {
		c.add(comingRow{what: comingHeld, from: x.Source, to: x.Destination})
	}
	for _, k := range checks {
		row := comingRow{what: comingThere, from: k.Src, to: k.Dst, subs: slices.Concat(k.Sidecars, k.Bring)}
		switch {
		case c.listed[k.Src]:
			continue
		case !k.Verified():
			row.what, row.why, row.subs = comingStays, k.Problem, nil
		case k.Instead != "":
			row.what = comingKept
			fallthrough
		default:
			row.why = behind("", k)
		}
		c.add(row)
	}
}

// photos adds the photo sets, and counts them.
func (c *comings) photos(p *steps.PhotoPlan) *mcpPhotos {
	if p == nil || len(p.Items)+p.Present == 0 {
		return nil
	}
	out := &mcpPhotos{Present: p.Present}
	for _, it := range p.Items {
		c.sizes[it.Src] = it.Size
		row := comingRow{what: comingPhotos, from: it.Src, to: it.Dst, why: it.Conflict}
		if it.Conflict == "" {
			out.Bring++
		} else {
			out.Taken++
			row.what = comingTaken
		}
		c.add(row)
	}
	return out
}

// askedServer is the destination's server. It says that it failed, and once
// it has, asks it nothing more: a silent one would take as long every time.
type askedServer struct {
	server.Server
	j      *job
	failed atomic.Pointer[coded]
}

func (s *askedServer) lost() error {
	if e := s.failed.Load(); e != nil {
		return e
	}
	return nil
}

func asked[T any](ctx context.Context, s *askedServer, f func(context.Context) (T, error)) (T, error) {
	var none T
	if err := s.lost(); err != nil {
		return none, err
	}
	const reading = "asking the destination's media server"
	s.j.Phase(reading, 0)
	v, err := f(server.WithSteps(ctx, func(done, total int) { s.j.Progress(reading, done, total) }))
	if err != nil && ctx.Err() == nil {
		s.failed.CompareAndSwap(nil, &coded{code: codeServer, say: "reading from the destination's media server failed", err: err})
		return none, s.lost()
	}
	return v, err
}

func (s *askedServer) OshashPaths(ctx context.Context, hashes []string) (map[string][]string, error) {
	return asked(ctx, s, func(ctx context.Context) (map[string][]string, error) { return s.Server.OshashPaths(ctx, hashes) })
}

// Held passes on what config.ignore holds back.
func (s *askedServer) Held(ctx context.Context, hashes []string) (map[string][]string, error) {
	return asked(ctx, s, func(ctx context.Context) (map[string][]string, error) { return server.Held(ctx, s.Server, hashes) })
}

func (s *askedServer) ScenesByOshash(ctx context.Context, hashes []string) (map[string]server.Scene, error) {
	return asked(ctx, s, func(ctx context.Context) (map[string]server.Scene, error) {
		return s.Server.ScenesByOshash(ctx, hashes)
	})
}

func (s *askedServer) ScenesByStashID(ctx context.Context, ids []string) (map[string][]server.Scene, error) {
	return asked(ctx, s, func(ctx context.Context) (map[string][]server.Scene, error) {
		return s.Server.ScenesByStashID(ctx, ids)
	})
}

func (s *askedServer) ScenesLasting(ctx context.Context, lengths []float64, within float64) ([]server.Scene, error) {
	return asked(ctx, s, func(ctx context.Context) ([]server.Scene, error) { return s.Server.ScenesLasting(ctx, lengths, within) })
}

// onlyLook opens a host that can be read and nothing else.
func (m *mcpServer) onlyLook(ctx context.Context, j *job, side string, s config.SSH) (*lookFS, error) {
	fs, err := m.openHost(ctx, side, s, mcpDial)
	if err != nil {
		return nil, err
	}
	return &lookFS{fs: fs, m: m, side: side, read: func() { j.Step("looking at files on both hosts") }}, nil
}

// lookFS reads a host's files, and refuses to change them or to run
// commands. Once one read has taken too long it gives the host up: every
// other file would take as long.
type lookFS struct {
	fs   files.FS
	m    *mcpServer
	side string
	read func()
	gone atomic.Pointer[coded]
}

var errOnlyLooks = errors.New("nothing may be changed here")

func (l *lookFS) lost() error {
	if e := l.gone.Load(); e != nil {
		return e
	}
	return nil
}

func looked[T any](ctx context.Context, l *lookFS, f func(context.Context) (T, error)) (T, error) {
	var none T
	if err := l.lost(); err != nil {
		return none, err
	}
	v, err := within(ctx, l.m, l.m.quiet, f, nil)
	l.read()
	switch {
	case err == nil, errors.Is(err, files.ErrNotExist), ctx.Err() != nil:
		return v, err
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, ssh.ErrDown):
		// ErrDown has the steps stop as well.
		if l.gone.CompareAndSwap(nil, &coded{code: codeHost, say: "the " + l.side + " host stopped answering", err: errors.Join(err, ssh.ErrDown)}) {
			go func() { _ = l.fs.Close() }()
		}
		return none, l.lost()
	}
	return none, &coded{code: codeHost, say: "the " + l.side + " host's files cannot be read", err: err}
}

func (l *lookFS) Stat(ctx context.Context, p string) (files.Info, error) {
	return looked(ctx, l, func(ctx context.Context) (files.Info, error) { return l.fs.Stat(ctx, p) })
}

func (l *lookFS) ReadDir(ctx context.Context, dir string) ([]files.Info, error) {
	return looked(ctx, l, func(ctx context.Context) ([]files.Info, error) { return l.fs.ReadDir(ctx, dir) })
}

func (l *lookFS) ReadAt(ctx context.Context, p string, off int64, n int) ([]byte, error) {
	return looked(ctx, l, func(ctx context.Context) ([]byte, error) { return l.fs.ReadAt(ctx, p, off, n) })
}

func (l *lookFS) ReadFile(ctx context.Context, p string) ([]byte, error) {
	return looked(ctx, l, func(ctx context.Context) ([]byte, error) { return l.fs.ReadFile(ctx, p) })
}

func (l *lookFS) FreeSpace(ctx context.Context, p string) (int64, error) {
	return looked(ctx, l, func(ctx context.Context) (int64, error) { return l.fs.FreeSpace(ctx, p) })
}

func (l *lookFS) Close() error                                  { return l.fs.Close() }
func (*lookFS) MkdirAll(context.Context, string) error          { return errOnlyLooks }
func (*lookFS) Link(context.Context, string, string) error      { return errOnlyLooks }
func (*lookFS) Remove(context.Context, string) error            { return errOnlyLooks }
func (*lookFS) WriteFile(context.Context, string, []byte) error { return errOnlyLooks }
func (*lookFS) Run(context.Context, ...string) ([]byte, error)  { return nil, errOnlyLooks }
func (*lookFS) Stream(context.Context, io.Reader, func(string), ...string) error {
	return errOnlyLooks
}

var (
	_ files.Streamer = (*lookFS)(nil)
)
