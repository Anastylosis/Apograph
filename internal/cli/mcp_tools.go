package cli

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/doctor"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/steps"
	"github.com/Anastylosis/shared/bytesize"
)

type noArgs struct{}

func newKey() []byte {
	k := make([]byte, 32)
	_, _ = rand.Read(k) // it never fails
	return k
}

// openServer dials one side's server, for no longer than limit.
func (m *mcpServer) openServer(ctx context.Context, side string, limit time.Duration) (server.Server, error) {
	srv, err := alone(ctx, m, "server "+side, limit, func(ctx context.Context) (server.Server, error) {
		m.scrub.learnFiles(m.cfg)
		return m.logins.open(ctx, m.cfg, side)
	}, nil)
	if err != nil {
		return nil, &coded{code: codeServer, say: "the " + side + "'s media server cannot be used", err: err}
	}
	return srv, nil
}

// openHost dials a host, for no longer than limit. The connection goes when
// ctx ends, which frees whatever waits for a host that has gone silent.
func (m *mcpServer) openHost(ctx context.Context, side string, s config.SSH, limit time.Duration) (files.FS, error) {
	fs, err := alone(ctx, m, "host "+side, limit, func(ctx context.Context) (files.FS, error) {
		m.scrub.learnFiles(m.cfg)
		return dialFS(ctx, s)
	}, func(fs files.FS) { _ = fs.Close() })
	if err != nil {
		return nil, &coded{code: codeHost, say: "the " + side + " host cannot be reached over SSH", err: err}
	}
	context.AfterFunc(ctx, func() { _ = fs.Close() })
	return fs, nil
}

type mcpCheck struct {
	Side   string `json:"side" names:"none" jsonschema:"local, source or destination"`
	Name   string `json:"name" names:"none"`
	Status string `json:"status" names:"none" jsonschema:"ok, warn, fail or skip"`
	// Without names check gives words of Apograph's own.
	Detail string `json:"detail,omitempty" names:"none"`
}

type mcpSetup struct {
	OK     bool       `json:"ok" jsonschema:"nothing failed; there may be warnings"`
	Allow  []string   `json:"allowed_groups" names:"none" jsonschema:"what mcp.allow in the config lets you change; none: you only look"`
	Failed int        `json:"failed"`
	Warned int        `json:"warnings"`
	Checks []mcpCheck `json:"checks"`
	More   int        `json:"more_checks,omitempty"`
}

func (m *mcpServer) setup(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (mcpSetup, error) {
	select {
	case m.checking <- struct{}{}:
	default:
		return mcpSetup{}, &mcpError{Code: codeBusy, Message: "the setup is being checked already; ask again in a minute"}
	}
	var held sync.WaitGroup
	defer func() { go func() { held.Wait(); <-m.checking }() }()

	src, dst, err := doctorSides(m.cfg, nil, true)
	if err != nil {
		return mcpSetup{}, &coded{code: codeConfig, say: "Apograph's config has a mistake", err: err}
	}
	parts := []struct {
		side string
		run  func(context.Context) []doctor.Check
	}{
		{"local", func(context.Context) []doctor.Check { return []doctor.Check{doctor.Journal(m.cfg.Journal)} }},
		{"source", func(ctx context.Context) []doctor.Check { return m.checkSide(ctx, src, m.cfg.Source.SSH) }},
		{"destination", func(ctx context.Context) []doctor.Check { return m.checkSide(ctx, dst, m.cfg.Destination.SSH) }},
	}
	found := make([][]doctor.Check, len(parts))
	var wg sync.WaitGroup
	for i, p := range parts {
		held.Add(1)
		wg.Go(func() {
			checks, err := within(ctx, m, m.look+m.spare, func(ctx context.Context) ([]doctor.Check, error) {
				defer held.Done()
				ctx, cancel := context.WithTimeout(ctx, m.look)
				defer cancel()
				return p.run(ctx), nil
			}, nil)
			if err != nil {
				checks = []doctor.Check{{Side: p.side, Name: "checks", Status: doctor.Fail, Err: &coded{code: codeHost, say: "the checks were given up", err: err}}}
			}
			found[i] = checks
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return mcpSetup{}, ctx.Err()
	}
	out := mcpSetup{Checks: []mcpCheck{}, Allow: append([]string{}, m.cfg.MCP.Allow...)}
	room := mcpAnswer
	var rows []mcpCheck
	for _, c := range slices.Concat(found...) {
		switch c.Status {
		case doctor.Fail:
			out.Failed++
		case doctor.Warn:
			out.Warned++
		}
		rows = append(rows, m.check(c))
	}
	out.OK = out.Failed == 0
	for n := 0; n < len(rows) && n < mcpChecks; {
		some, next := part(rows, n, &room)
		out.Checks = append(out.Checks, some...)
		if n = next; n == 0 || room <= 0 {
			break
		}
	}
	out.More = len(rows) - len(out.Checks)
	return out, nil
}

func (m *mcpServer) checkSide(ctx context.Context, s doctor.Side, h config.SSH) []doctor.Check {
	limit := min(mcpDial, m.look/2)
	s.OpenServer = func(ctx context.Context) (server.Server, error) { return m.openServer(ctx, s.Name, limit) }
	if s.OpenFS != nil {
		s.OpenFS = func(ctx context.Context) (files.FS, error) { return m.openHost(ctx, s.Name, h, limit) }
	}
	return doctor.Run(ctx, s).Checks
}

func (m *mcpServer) check(c doctor.Check) mcpCheck {
	out := mcpCheck{Side: c.Side, Name: c.Name, Status: string(c.Status)}
	switch {
	case c.Err != nil:
		var known *coded
		if !errors.As(c.Err, &known) {
			c.Err = &coded{code: codeServer, say: "it did not answer as it should", err: c.Err}
		}
		out.Detail = m.explain(c.Err).Message
	case !m.showNames:
		out.Detail = plainDetail(c)
	case c.Name == "ssh" && c.Status == doctor.OK:
		out.Detail = "connected"
	default:
		out.Detail = m.text(c.Detail, 2*mcpText)
	}
	return out
}

var freeSpace = regexp.MustCompile(`: ([\d.]+ [KMGTPE]?i?B) free$`)

// plainDetail is what goes through without --show-names: details written by
// Apograph alone, and words of our own for those that may quote a path, a
// host or a command.
func plainDetail(c doctor.Check) string {
	name, _, _ := strings.Cut(c.Name, " ")
	if c.Status == doctor.OK || c.Status == doctor.Skip {
		switch name {
		case "latency":
			return c.Detail
		case "space":
			if n := freeSpace.FindStringSubmatch(c.Detail); n != nil {
				return n[1] + " free"
			}
		}
		return ""
	}
	say, ok := map[string]string{
		"server":       "the media server needs a look, or is not the version Apograph is tested with",
		"capabilities": "this kind of server lacks something, so some steps are skipped",
		"rsync":        "rsync does not run on this host",
		"sha256sum":    "sha256sum does not work on this host",
		"latency":      "the host is far away or slow to answer",
		"storage":      "a scrub, resilver or resync keeps the disks busy",
		"zfs":          "a dataset has small records, so reading videos is slow",
		"paths":        "the server's paths do not lead to the same files on the host",
		"outside":      "the media server scans this folder, or its library folders cannot be read",
		"space":        "the free space cannot be read",
		"same":         "the two folders are not on one filesystem, or cannot be read",
		"write":        "the SSH user may not write there",
		"copy":         "the source host cannot log in to the destination",
		"journal":      "an earlier run did not finish; `apograph undo` reverses it",
		"run":          "a run is in progress, maybe from another computer",
	}[name]
	if !ok {
		say = "it needs a look"
	}
	return say + "; `apograph doctor` says more"
}

type listArgs struct {
	Offset int `json:"offset,omitempty" jsonschema:"next_offset of the part before"`
}

type mcpEntry struct {
	ID       string   `json:"id" names:"none" jsonschema:"for plan_move and the previews; the number is its place in the list"`
	Kind     string   `json:"kind" names:"none" jsonschema:"performer or studio"`
	Name     string   `json:"name,omitempty" names:"hide"`
	Fallback string   `json:"fallback,omitempty" names:"hide" jsonschema:"top folder for scenes with no studio, when not its own name"`
	Except   []string `json:"except,omitempty" names:"hide" jsonschema:"studios and performers left out"`
	Excluded int      `json:"excluded,omitempty" jsonschema:"how many studios and performers are left out"`
}

type mcpList struct {
	Total      int        `json:"total"`
	Entries    []mcpEntry `json:"entries"`
	NextOffset int        `json:"next_offset,omitempty"`
}

// entries reads the list, for no longer than a call may take: it may be on
// a folder that does not answer.
func (m *mcpServer) entries(ctx context.Context) ([]list.Entry, error) {
	if m.cfg.List == "" {
		return nil, &mcpError{Code: codeConfig, Message: "the config sets no list file"}
	}
	got, err := alone(ctx, m, "list", min(m.wait, mcpDial), func(context.Context) ([]list.Entry, error) {
		m.scrub.learnFiles(m.cfg)
		return list.Load(m.cfg.List)
	}, nil)
	if err != nil {
		return nil, &coded{code: codeList, say: "the list cannot be read", err: err}
	}
	return got, nil
}

// entryID names an entry without giving its name away: its place, for the
// person, and a tag that stays with it when the list changes.
func (m *mcpServer) entryID(i int, e list.Entry) string { return fmt.Sprintf("%d-%s", i+1, m.tag(e)) }

func (m *mcpServer) tag(e list.Entry) string {
	h := hmac.New(sha256.New, m.key)
	h.Write([]byte(e.Kind() + "\x00" + e.Name()))
	return hex.EncodeToString(h.Sum(nil))[:12]
}

func (m *mcpServer) list(ctx context.Context, _ *mcp.CallToolRequest, in listArgs) (mcpList, error) {
	if in.Offset < 0 {
		return mcpList{}, mcpInvalid("offset cannot be negative")
	}
	all, err := m.entries(ctx)
	if err != nil {
		return mcpList{}, err
	}
	first := min(in.Offset, len(all))
	last := min(first+mcpRows, len(all))
	rows := make([]mcpEntry, last-first)
	for i, e := range all[first:last] {
		except := slices.Concat(e.ExcludeStudios, e.ExcludePerformers)
		rows[i] = mcpEntry{ID: m.entryID(first+i, e), Kind: e.Kind(), Excluded: len(except)}
		if !m.showNames {
			continue
		}
		rows[i].Name, rows[i].Fallback = m.value(e.Name(), mcpText), m.value(e.Fallback, mcpText)
		for _, x := range except[:min(len(except), mcpNames)] {
			rows[i].Except = append(rows[i].Except, m.value(x, mcpText))
		}
	}
	room := mcpAnswer
	out := mcpList{Total: len(all)}
	out.Entries, _ = part(rows, 0, &room)
	if first+len(out.Entries) < len(all) {
		out.NextOffset = first + len(out.Entries)
	}
	return out, nil
}

type planArgs struct {
	Entry     string `json:"entry,omitempty" jsonschema:"an entry's id from show_list; give this, performer or studio"`
	Performer string `json:"performer,omitempty" jsonschema:"a performer's name as the media server has it"`
	Studio    string `json:"studio,omitempty" jsonschema:"a studio's name as the media server has it; its sub-studios are included"`
	Library   string `json:"library,omitempty" jsonschema:"source, the default: names the files would get when brought over. destination: names files already there should have by their metadata now"`
}

type mcpPlan struct {
	Library string `json:"library" names:"none"`
	Entry   string `json:"entry,omitempty" names:"none"`
	Scenes  int    `json:"scenes"`
	Files   int    `json:"files"`
	Size    string `json:"size" names:"none"`
	// Changing is worth telling only on the destination.
	Changing     int            `json:"files_with_a_new_place" jsonschema:"files whose name is not the one their metadata gives"`
	Unidentified int            `json:"unidentified" jsonschema:"files that cannot be named, mostly for want of a title or studio"`
	Notes        map[string]int `json:"notes,omitempty" names:"none" jsonschema:"files by note"`
	Root         string         `json:"root,omitempty" names:"hide" jsonschema:"where the folders and to start"`
	Folders      []mcpFolder    `json:"folders,omitempty" jsonschema:"the folders with the most files"`
	MoreFolders  int            `json:"more_folders,omitempty"`
	Rows         []mcpPlanned   `json:"rows" jsonschema:"the files, unidentified ones first"`
}

type mcpFolder struct {
	Folder string `json:"folder" names:"hide"`
	Files  int    `json:"files"`
}

type mcpPlanned struct {
	Scene string   `json:"scene" names:"none" jsonschema:"the scene's id on that library's media server"`
	From  string   `json:"from,omitempty" names:"hide"`
	To    string   `json:"to,omitempty" names:"hide"`
	Stays bool     `json:"stays,omitempty" jsonschema:"it has that name already"`
	Size  string   `json:"size" names:"none"`
	Notes []string `json:"notes,omitempty" names:"none"`
}

// planResult is a finished plan, as the AI may see it.
type planResult struct {
	head mcpPlan
	rows []mcpPlanned
}

func (r *planResult) part(offset int, room *int) (*mcpPlan, int) {
	out := r.head
	if offset > 0 {
		out.Folders, out.MoreFolders, out.Notes = nil, 0, nil
	} else {
		half := *room / 2
		out.Folders, _ = part(r.head.Folders, 0, &half)
		out.MoreFolders += len(r.head.Folders) - len(out.Folders)
	}
	next := 0
	half := *room / 2
	out.Rows, next = part(r.rows, offset, &half)
	return &out, next
}

// chosen is the list's entry, performer or studio a call names, and the
// entry's id when it is one.
func (m *mcpServer) chosen(ctx context.Context, entry, performer, studio string) (list.Entry, string, error) {
	given := 0
	for _, s := range []string{entry, performer, studio} {
		if s != "" {
			given++
		}
		if len(s) > 1000 {
			return list.Entry{}, "", mcpInvalid("a name is too long")
		}
	}
	if given != 1 {
		return list.Entry{}, "", mcpInvalid("give one of entry, performer and studio")
	}
	if entry == "" {
		return list.Entry{Performer: performer, Studio: studio}, "", nil
	}
	all, err := m.entries(ctx)
	if err != nil {
		return list.Entry{}, "", err
	}
	_, tag, _ := strings.Cut(entry, "-")
	i := slices.IndexFunc(all, func(e list.Entry) bool { return m.tag(e) == tag })
	if i < 0 {
		return list.Entry{}, "", &mcpError{Code: codeNotFound, Message: "no entry of the list has that id; show_list gives them, and they change when the app restarts"}
	}
	return all[i], m.entryID(i, all[i]), nil
}

func (m *mcpServer) planMove(ctx context.Context, req *mcp.CallToolRequest, in planArgs) (mcpJob, error) {
	side := cmp.Or(in.Library, "source")
	if side != "source" && side != "destination" {
		return mcpJob{}, mcpInvalid("library must be source or destination")
	}
	e, id, err := m.chosen(ctx, in.Entry, in.Performer, in.Studio)
	if err != nil {
		return mcpJob{}, err
	}
	return m.start(ctx, req, toolPlan, func(ctx context.Context, j *job) error {
		p, err := m.makePlan(ctx, j, side, e)
		if err != nil {
			return err
		}
		p.head.Entry = id
		j.mu.Lock()
		defer j.mu.Unlock()
		j.plan = p
		return nil
	})
}

// durations is durationsFor, for no longer than a call may take: its key may
// be in a file on a folder that does not answer.
func (m *mcpServer) durations(ctx context.Context, j *job) (plan.Durations, error) {
	d, err := alone(ctx, m, "stash-box key", min(m.wait, mcpDial), func(context.Context) (plan.Durations, error) {
		return durationsFor(m.cfg)
	}, nil)
	if err != nil {
		return nil, &coded{code: codeConfig, say: "layout.duplicates_box cannot be used", err: err}
	}
	if d == nil {
		return nil, nil
	}
	return func(ctx context.Context, endpoint string, ids []string) (map[string]int, error) {
		j.step("asking the stash-box for durations", 0, 0)
		found, err := d(ctx, endpoint, ids)
		if err != nil {
			err = &coded{code: codeBox, say: "the stash-box of layout.duplicates_box does not answer", err: err}
		}
		return found, err
	}, nil
}

func (m *mcpServer) makePlan(ctx context.Context, j *job, side string, e list.Entry) (*planResult, error) {
	if _, err := plan.RulesFrom(m.cfg.Layout); err != nil || m.cfg.Layout.DestRoot == "" {
		return nil, &mcpError{Code: codeConfig, Message: "the config's layout section is not complete; `apograph plan` says what is missing"}
	}
	reading := "reading scenes from the " + side
	ctx = server.WithSteps(ctx, func(done, total int) { j.step(reading, done, total) })
	sel, p, err := planEntries(ctx, m.cfg, planAsk{
		side: side, entries: []list.Entry{e},
		server: func(ctx context.Context) (server.Server, error) {
			j.step("asking the "+side+"'s media server", 0, 0)
			srv, err := m.openServer(ctx, side, mcpDial)
			if err == nil {
				j.step(reading, 0, 0)
			}
			return srv, err
		},
		durations: func(ctx context.Context) (plan.Durations, error) { return m.durations(ctx, j) },
	})
	var known *coded
	switch {
	case err == nil:
	case errors.Is(err, server.ErrNotFound), sel == nil && errors.As(err, &known):
		return nil, err
	case sel == nil && j.at(reading):
		return nil, &coded{code: codeServer, say: "reading from the " + side + "'s media server failed", err: err}
	case sel == nil:
		return nil, &coded{code: codeFailed, say: "the plan cannot be made", err: err}
	default:
		return nil, m.planFailed(ctx, "the plan cannot be made", err, sel.Inputs)
	}
	return m.planned(side, sel.Inputs, p), nil
}

// tainted are the scenes with a key or password in what names are made of. A
// name is cut to a length, maybe through the key, so none of them is shown.
func (m *mcpServer) tainted(inputs []plan.Input) map[string]bool {
	out := map[string]bool{}
	for _, in := range inputs {
		sc := in.Scene
		made := []string{in.Fallback, sc.Title, sc.Date, sc.Code}
		for _, p := range sc.Performers {
			made = append(made, p.Name)
		}
		for s := sc.Studio; s != nil; s = s.Parent {
			made = append(made, s.Name)
		}
		for _, f := range sc.Files {
			made = append(made, f.Path)
		}
		if slices.ContainsFunc(made, func(t string) bool { return m.scrub.value(t) != t }) {
			out[sc.ID] = true
		}
	}
	return out
}

// planFailed is err with its code. Its text may quote planned names, so it
// goes when one of them is tainted.
func (m *mcpServer) planFailed(ctx context.Context, say string, err error, inputs []plan.Input) error {
	c := &coded{code: codeFailed, say: say, err: err}
	_ = errors.As(err, &c)
	if ctx.Err() == nil && len(m.tainted(inputs)) > 0 {
		c = &coded{code: c.code, say: c.say, err: errors.New("the reason may hold a key or password, so it is not shown")}
	}
	return c
}

func (j *job) at(doing string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.doing == doing
}

func (m *mcpServer) planned(side string, inputs []plan.Input, p *plan.Plan) *planResult {
	root := strings.TrimSuffix(m.cfg.Layout.DestRoot, "/")
	out := &planResult{head: mcpPlan{Library: side, Scenes: len(inputs), Files: len(p.Rows), Notes: map[string]int{}}}
	tainted := m.tainted(inputs)
	folders := map[string]int{}
	var size int64
	var rest []mcpPlanned
	for _, r := range p.Rows {
		size += r.Size
		if r.Moves() {
			out.head.Changing++
		}
		row := mcpPlanned{Scene: m.value(r.SceneID, mcpText), Stays: !r.Moves(), Size: bytesize.Format(r.Size), Notes: r.Notes}
		lost := false
		for _, n := range r.Notes {
			lost = lost || strings.HasPrefix(n, "unidentified")
			n, _, _ = strings.Cut(n, "(")
			out.head.Notes[n]++
		}
		if m.showNames {
			to := strings.TrimPrefix(r.Dst, root+"/")
			folder := path.Dir(to)
			if tainted[r.SceneID] {
				to, folder = hidden, hidden
			}
			row.From, row.To = m.value(r.Src, 2*mcpText), m.value(to, 2*mcpText)
			folders[folder]++
		}
		if lost {
			out.head.Unidentified++
			out.rows = append(out.rows, row)
		} else {
			rest = append(rest, row)
		}
	}
	out.rows = append(out.rows, rest...)
	out.head.Size = bytesize.Format(size)
	if !m.showNames {
		return out
	}
	out.head.Root = m.value(root, mcpText)
	var all []mcpFolder
	for f, n := range folders {
		all = append(all, mcpFolder{m.value(f, mcpText), n})
	}
	slices.SortFunc(all, func(a, b mcpFolder) int {
		return cmp.Or(cmp.Compare(b.Files, a.Files), strings.Compare(a.Folder, b.Folder))
	})
	out.head.MoreFolders = max(0, len(all)-mcpFolders)
	out.head.Folders = slices.Clone(all[:min(len(all), mcpFolders)])
	return out
}

type mcpQuarantine struct {
	KeepDays int             `json:"keep_days" jsonschema:"a purge deletes only days at least this old"`
	Sides    []mcpQSide      `json:"sides"`
	Days     []mcpQuarantDay `json:"days" jsonschema:"each day's folder, the oldest first on each side"`
}

type mcpQSide struct {
	Side   string    `json:"side" names:"none" jsonschema:"source: originals that were moved. destination: files a better encode replaced"`
	Folder string    `json:"folder,omitempty" names:"hide"`
	Days   int       `json:"days"`
	Files  int       `json:"files"`
	Size   string    `json:"size" names:"none"`
	Due    int       `json:"files_a_purge_may_delete"`
	Error  *mcpError `json:"error,omitempty" jsonschema:"why this side could not be read; its numbers then say nothing"`
}

type mcpQuarantDay struct {
	Side  string `json:"side" names:"none"`
	Day   string `json:"day" names:"none"`
	Files int    `json:"files"`
	Size  string `json:"size" names:"none"`
	Due   bool   `json:"purge_may_delete"`
}

type quarantineResult struct {
	head mcpQuarantine
	days []mcpQuarantDay
}

func (r *quarantineResult) part(offset int, room *int) (*mcpQuarantine, int) {
	out, next := r.head, 0
	out.Days, next = part(r.days, offset, room)
	return &out, next
}

func (m *mcpServer) quarantine(ctx context.Context, req *mcp.CallToolRequest, _ noArgs) (mcpJob, error) {
	where := quarantines(m.cfg)
	if len(where) == 0 {
		return mcpJob{}, &mcpError{Code: codeConfig, Message: "neither quarantine.dir nor quarantine.destination_dir is set, so nothing is quarantined"}
	}
	return m.start(ctx, req, toolQuarantine, func(ctx context.Context, j *job) error {
		found := make([][]steps.Day, len(where))
		errs := make([]error, len(where))
		var wg sync.WaitGroup
		j.step("asking the hosts", 0, 0)
		for i, q := range where {
			wg.Go(func() {
				errs[i] = m.guarded(func() (err error) { found[i], err = m.quarantineDays(ctx, j, q); return err })
			})
		}
		wg.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		out := &quarantineResult{head: mcpQuarantine{KeepDays: m.cfg.Quarantine.Days}}
		for i, q := range where {
			side := mcpQSide{Side: q.side, Days: len(found[i]), Error: m.explain(errs[i])}
			if m.showNames {
				side.Folder = m.value(q.dir, mcpText)
			}
			var size int64
			for _, d := range found[i] {
				side.Files += d.Files
				size += d.Bytes
				if d.Due {
					side.Due += d.Files
				}
				out.days = append(out.days, mcpQuarantDay{Side: q.side, Day: d.Day, Files: d.Files, Size: bytesize.Format(d.Bytes), Due: d.Due})
			}
			side.Size = bytesize.Format(size)
			out.head.Sides = append(out.head.Sides, side)
		}
		j.mu.Lock()
		defer j.mu.Unlock()
		j.quarantine = out
		return nil
	})
}

func (m *mcpServer) quarantineDays(ctx context.Context, j *job, q quarantine) ([]steps.Day, error) {
	days, err := q.days(ctx, func(ctx context.Context, s config.SSH) (files.FS, error) {
		fs, err := m.openHost(ctx, q.side, s, mcpDial)
		if err != nil {
			return nil, err
		}
		return counting{fs, m, func() { j.count("reading the quarantine's folders") }}, nil
	}, m.cfg.Quarantine.Days)
	var known *coded
	if err != nil && !errors.As(err, &known) {
		err = &coded{code: codeHost, say: "the " + q.side + "'s quarantine cannot be read", err: err}
	}
	return days, err
}

// counting tells of every folder read, and gives up on one that takes too
// long: a host may answer while its disk does not.
type counting struct {
	files.FS
	m    *mcpServer
	read func()
}

func (c counting) ReadDir(ctx context.Context, dir string) ([]files.Info, error) {
	out, err := within(ctx, c.m, c.m.quiet, func(ctx context.Context) ([]files.Info, error) { return c.FS.ReadDir(ctx, dir) }, nil)
	c.read()
	return out, err
}
