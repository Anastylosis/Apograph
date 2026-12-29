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
	"github.com/Anastylosis/Apograph/internal/doctor"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/steps"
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
)

var comingOrder = []string{comingAsk, comingTaken, comingStays, comingRenamed, comingHeld, comingReplaces, comingComes, comingKept}

type mcpPreview struct {
	Entry    string `json:"entry,omitempty"`
	Mode     string `json:"mode" jsonschema:"move: originals go to quarantine once verified. copy: they stay"`
	Scenes   int    `json:"scenes"`
	Bring    int    `json:"files_to_bring"`
	Size     string `json:"size_to_copy" jsonschema:"photo sets included"`
	Present  int    `json:"already_there"`
	Excluded int    `json:"left_out_by_config,omitempty"`
	Free     string `json:"staging_free,omitempty"`
	NoRoom   bool   `json:"not_enough_space,omitempty" jsonschema:"a run would refuse to start"`
	// In move mode.
	Quarantine int `json:"originals_to_quarantine" jsonschema:"at most: each is verified first"`
	Stay       int `json:"originals_that_stay" jsonschema:"not verified on the destination, which may lack them"`

	Photos *mcpPhotos  `json:"photo_sets,omitempty"`
	Rows   []mcpComing `json:"rows" jsonschema:"the files that are not simply there already, those that need a look first"`
}

type mcpPhotos struct {
	Bring   int `json:"to_bring"`
	Present int `json:"already_there"`
	Taken   int `json:"name_taken,omitempty"`
}

type mcpComing struct {
	Scene string `json:"scene,omitempty" jsonschema:"the scene's id on the source's media server"`
	What  string `json:"what" jsonschema:"needs_decision: the destination has or gets another encode of the scene, and the person must choose, or a choice in the config cannot be carried out. name_taken: skipped, another file has its name. stays: the original stays, as its copy on the destination cannot be verified. renamed_there: the destination's server does not know the file's present name yet. held_there: the destination's copy is one the config ignores. replaces: it takes the place of a worse encode. comes: it is brought over. other_kept: the destination's encode is kept instead"`
	From  string `json:"from,omitempty"`
	To    string `json:"to,omitempty"`
	Size  string `json:"size,omitempty"`
	Why   string `json:"why,omitempty"`
}

type previewResult struct {
	head mcpPreview
	rows []mcpComing
}

func (r *previewResult) part(offset int, room *int) (*mcpPreview, int) {
	out, next := r.head, 0
	out.Rows, next = part(r.rows, offset, room)
	return &out, next
}

func (m *mcpServer) preview(ctx context.Context, req *mcp.CallToolRequest, in previewArgs) (mcpJob, error) {
	e, id, err := m.chosen(ctx, in.Entry, in.Performer, in.Studio)
	if err != nil {
		return mcpJob{}, err
	}
	return m.start(ctx, req, toolPreview, func(ctx context.Context, j *job) error {
		p, err := m.makePreview(ctx, j, e)
		if err != nil {
			return err
		}
		p.head.Entry = id
		j.mu.Lock()
		defer j.mu.Unlock()
		j.preview = p
		return nil
	})
}

// makePreview is the dry run of `apograph run`, on hosts that refuse to
// change anything.
func (m *mcpServer) makePreview(ctx context.Context, j *job, e list.Entry) (*previewResult, error) {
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
	j.step("connecting", 0, 0)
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
	j.step(reading, 0, 0)
	picked, err := selectEntries(server.WithSteps(ctx, func(done, total int) { j.step(reading, done, total) }), src, []list.Entry{e}, false, nil)
	if err != nil {
		if errors.Is(err, server.ErrNotFound) {
			return nil, err
		}
		return nil, &coded{code: codeServer, say: "reading from the source's media server failed", err: err}
	}
	failed := func(err error) error { return m.planFailed(ctx, "the preview cannot be made", err, picked.Inputs) }
	j.step("comparing with the destination", 0, 0)
	sel, err := steps.Select(ctx, env, picked.Inputs)
	if err != nil {
		return nil, failed(err)
	}
	rep := runReport{}
	if rep.Photos, err = planPhotos(ctx, env, m.cfg, []list.Entry{e}, &rep); err != nil {
		return nil, failed(err)
	}
	if rep.Free, err = env.DstFS.FreeSpace(ctx, env.Staging); err != nil {
		rep.Free = -1
	}
	if rep.Move, err = planMove(ctx, env, m.cfg, m.cfg.Mode, picked, sel); err != nil {
		return nil, failed(err)
	}
	if err := errors.Join(ctx.Err(), srcFS.lost(), dstFS.lost(), there.lost()); err != nil {
		return nil, err
	}
	return m.previewed(env, picked, sel, &rep), nil
}

func (m *mcpServer) previewed(env *steps.Env, picked *picked, sel *steps.Selection, rep *runReport) *previewResult {
	scenes, sizes := map[string]string{}, map[string]int64{}
	for _, in := range picked.Inputs {
		for _, f := range in.Scene.Files {
			p := env.SrcPaths.ToHost(f.Path)
			scenes[p], sizes[p] = in.Scene.ID, f.Size
		}
	}
	tainted := m.tainted(picked.Inputs)
	root := strings.TrimSuffix(m.cfg.Layout.DestRoot, "/")
	out := &previewResult{head: mcpPreview{Mode: m.cfg.Mode, Scenes: sel.Scenes, Present: len(sel.Present), Excluded: len(sel.Excluded)}}
	h := &out.head
	add := func(what, from, to, why string) {
		row := mcpComing{Scene: m.value(scenes[from], mcpText), What: what}
		if n := sizes[from]; n > 0 {
			row.Size = doctor.Bytes(n)
		}
		if m.showNames {
			if tainted[scenes[from]] {
				to, why = hidden, ""
			}
			row.From, row.To, row.Why = m.value(from, 2*mcpText), m.value(strings.TrimPrefix(to, root+"/"), 2*mcpText), m.text(why, mcpText)
		}
		out.rows = append(out.rows, row)
	}
	for _, it := range sel.Items {
		what, why := comingComes, it.Conflict
		switch {
		case it.Conflict != "":
			what = comingTaken
		case it.Replaces != nil:
			what, why = comingReplaces, it.Replaces.Why
		}
		if what != comingTaken {
			h.Bring++
		}
		add(what, it.Src, it.Dst, why)
	}
	unverified, listed := map[string]bool{}, map[string]bool{}
	for _, c := range rep.Move.Checks {
		unverified[c.Src] = !c.Verified()
	}
	for _, s := range sel.Same {
		from := s.Source.Path
		switch {
		case undecided(s):
			add(comingAsk, from, s.Destination.Path, cmp.Or(s.Problem, s.Why))
			listed[from] = true
		case !unverified[from]:
			add(comingKept, from, s.Destination.Path, s.Why)
		}
	}
	for _, r := range sel.Renamed {
		add(comingRenamed, r.Source, r.OnDisk, "")
	}
	for _, x := range sel.Held {
		add(comingHeld, x.Source, x.Destination, "")
	}
	for _, c := range rep.Move.Checks {
		if c.Verified() {
			h.Quarantine++
			continue
		}
		h.Stay++
		if !listed[c.Src] {
			add(comingStays, c.Src, c.Dst, c.Problem)
		}
	}
	h.Quarantine += rep.Move.AfterCopy
	slices.SortStableFunc(out.rows, func(a, b mcpComing) int {
		return slices.Index(comingOrder, a.What) - slices.Index(comingOrder, b.What)
	})

	need := sel.Bytes() + rep.Photos.Bytes()
	h.Size = doctor.Bytes(need)
	if rep.Free >= 0 {
		h.Free, h.NoRoom = doctor.Bytes(rep.Free), rep.Free < need
	}
	if p := rep.Photos; p != nil && len(p.Items)+p.Present > 0 {
		h.Photos = &mcpPhotos{Present: p.Present}
		for _, it := range p.Items {
			if it.Conflict == "" {
				h.Photos.Bring++
			} else {
				h.Photos.Taken++
			}
		}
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
	s.j.begin(reading)
	v, err := f(server.WithSteps(ctx, func(done, total int) { s.j.step(reading, done, total) }))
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
	return &lookFS{fs: fs, m: m, side: side, read: func() { j.count("looking at files on both hosts") }}, nil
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
