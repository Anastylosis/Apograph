package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/doctor"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/cove"
	"github.com/Anastylosis/shared/jobs"
)

// patient is how long a test waits for what must happen, however slow the
// machine is.
const patient = time.Minute

// lookedAt is a server that fails the test when anything is changed on it.
type lookedAt struct {
	server.Server
	t *testing.T
	// before runs ahead of each read.
	before func(ctx context.Context) error
}

func (s lookedAt) wrote(what string) error {
	s.t.Errorf("a tool called %s", what)
	return errors.New("read-only")
}

func (s lookedAt) Scan(context.Context, []string) error                 { return s.wrote("Scan") }
func (s lookedAt) ScanVideos(context.Context, []string, []string) error { return s.wrote("ScanVideos") }
func (s lookedAt) AttachSubtitles(context.Context, []string) error {
	return s.wrote("AttachSubtitles")
}
func (s lookedAt) SetPhash(context.Context, string, string) error { return s.wrote("SetPhash") }
func (s lookedAt) Identify(context.Context, []string, server.IdentifyOptions) error {
	return s.wrote("Identify")
}
func (s lookedAt) UpdateScene(context.Context, string, server.SceneUpdate) error {
	return s.wrote("UpdateScene")
}
func (s lookedAt) EnsurePerformer(context.Context, string, string, *server.StashID) (string, error) {
	return "", s.wrote("EnsurePerformer")
}
func (s lookedAt) EnsureStudio(context.Context, string, *server.StashID, string) (string, error) {
	return "", s.wrote("EnsureStudio")
}
func (s lookedAt) EnsureTag(context.Context, string) (string, error) {
	return "", s.wrote("EnsureTag")
}
func (s lookedAt) SetPicture(context.Context, server.PictureOf, string, []byte) error {
	return s.wrote("SetPicture")
}
func (s lookedAt) FillPerformer(context.Context, string, server.StashID) error {
	return s.wrote("FillPerformer")
}
func (s lookedAt) AbsorbScene(context.Context, string, string, string) error {
	return s.wrote("AbsorbScene")
}
func (s lookedAt) ForgetFiles(context.Context, []server.File) error { return s.wrote("ForgetFiles") }
func (s lookedAt) Unmatch(context.Context, string) ([]string, error) {
	return nil, s.wrote("Unmatch")
}
func (s lookedAt) Generate(context.Context, []string) error { return s.wrote("Generate") }
func (s lookedAt) SetStudioParent(context.Context, string, string) error {
	return s.wrote("SetStudioParent")
}
func (s lookedAt) DeleteStudio(context.Context, string) error { return s.wrote("DeleteStudio") }
func (s lookedAt) TagGalleries(context.Context, string, string, string) (int, int, error) {
	return 0, 0, s.wrote("TagGalleries")
}

func (s lookedAt) ScenesByPerformer(ctx context.Context, name string) ([]server.Scene, error) {
	if s.before != nil {
		if err := s.before(ctx); err != nil {
			return nil, err
		}
	}
	return s.Server.ScenesByPerformer(ctx, name)
}

func (s lookedAt) Info(ctx context.Context) (server.Info, error) {
	if s.before != nil {
		if err := s.before(ctx); err != nil {
			return server.Info{}, err
		}
	}
	return s.Server.Info(ctx)
}

// lookedHost is a host that fails the test when anything is changed on it.
type lookedHost struct {
	*host
	t *testing.T
	// silent makes every listing hang until the connection is closed.
	silent bool
	closed chan struct{}
	once   *sync.Once
	ran    func(argv []string)
	asked  func()
}

func (h lookedHost) wrote(what string) error {
	h.t.Errorf("a tool called %s on a host", what)
	return errors.New("read-only")
}

func (h lookedHost) MkdirAll(context.Context, string) error          { return h.wrote("MkdirAll") }
func (h lookedHost) Link(context.Context, string, string) error      { return h.wrote("Link") }
func (h lookedHost) Remove(context.Context, string) error            { return h.wrote("Remove") }
func (h lookedHost) WriteFile(context.Context, string, []byte) error { return h.wrote("WriteFile") }

func (h lookedHost) Run(ctx context.Context, argv ...string) ([]byte, error) {
	h.ran(argv)
	return h.host.Run(ctx, argv...)
}

func (h lookedHost) ReadDir(ctx context.Context, dir string) ([]files.Info, error) {
	h.asked()
	if h.silent {
		<-h.closed
		return nil, errors.New("connection closed")
	}
	return h.host.ReadDir(ctx, dir)
}

func (h lookedHost) Close() error {
	h.once.Do(func() { close(h.closed) })
	return nil
}

type mcpLab struct {
	*world
	s      *mcp.ClientSession
	m      *mcpServer
	server *mcp.Server
	cfg    *config.Config
	stderr *syncBuffer

	mu         sync.Mutex
	ran        [][]string
	dialled    []config.SSH
	before     func(context.Context) error // ahead of each read of a server
	silent     bool                        // hosts that do not answer
	free       atomic.Bool                 // servers and hosts may be changed
	dirs       atomic.Int32
	dialServer func(name string) error
	dialHost   func(ctx context.Context) error
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func newMCPLab(t *testing.T, change func(*mcpLab, *mcpConfig)) *mcpLab {
	t.Helper()
	return newMCPLabIn(newWorld(t), change)
}

func newMCPLabIn(w *world, change func(*mcpLab, *mcpConfig)) *mcpLab {
	t := w.t
	t.Helper()
	lab := &mcpLab{world: w, stderr: &syncBuffer{}}
	lab.write("list.yaml", "- performer: Ada\n- studio: Solo\n  exclude_performers: [Bob]\n- performer: Nobody\n  fallback: Ada\n")
	lab.write("catchall/.quarantine/2020-01-02/Videos/a.mp4", "12345")
	lab.write("curated/.quarantine/"+time.Now().Format("2006-01-02")+"/videos/b.mp4", "123")
	lab.write("curated/incoming/keep.txt", "x")
	lab.write("curated/videos/keep.txt", "x")
	dialServer = func(_ context.Context, name string, _ config.Server, _ config.Prompter) (server.Server, error) {
		if lab.dialServer != nil {
			if err := lab.dialServer(name); err != nil {
				return nil, err
			}
		}
		if lab.free.Load() {
			return map[bool]server.Server{true: lab.src, false: lab.dst}[name == "source"], nil
		}
		if name == "source" {
			return lookedAt{lab.src, t, lab.before}, nil
		}
		return lookedAt{lab.dst, t, lab.before}, nil
	}
	dialFS = func(ctx context.Context, s config.SSH) (files.FS, error) {
		lab.mu.Lock()
		lab.dialled = append(lab.dialled, s)
		lab.mu.Unlock()
		if lab.dialHost != nil {
			if err := lab.dialHost(ctx); err != nil {
				return nil, err
			}
		}
		if lab.free.Load() {
			h := map[bool]*host{true: lab.srcH, false: lab.dstH}[s.Host == "source.test"]
			return h, h.lost()
		}
		h := lookedHost{host: lab.dstH, t: t, silent: lab.silent, closed: make(chan struct{}), once: &sync.Once{},
			asked: func() { lab.dirs.Add(1) },
			ran: func(argv []string) {
				lab.mu.Lock()
				defer lab.mu.Unlock()
				lab.ran = append(lab.ran, argv)
			}}
		if s.Host == "source.test" {
			h.host = lab.srcH
		}
		return h, h.lost()
	}
	cfg, err := config.Load(lab.config)
	if err != nil {
		t.Fatal(err)
	}
	c := mcpConfig{cfg: cfg, version: "test", showNames: true, stderr: lab.stderr, wait: patient, look: patient, spare: patient}
	if change != nil {
		change(lab, &c)
	}
	s, m, err := newMCPServer(c)
	if err != nil {
		t.Fatal(err)
	}
	lab.m, lab.server, lab.cfg = m, s, cfg
	st, ct := mcp.NewInMemoryTransports()
	if _, err := s.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	if lab.s, err = mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(), ct, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		idle := m.jobs.Close()
		_ = lab.s.Close()
		// Nothing may still use the fakes when the next test puts in its own.
		waitFor(t, "the jobs' end", idle)
		select {
		case m.checking <- struct{}{}:
		case <-time.After(patient):
			t.Error("a check of the setup never ended")
		}
	})
	return lab
}

func waitFor(t *testing.T, what string, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(patient):
		t.Fatalf("waited in vain for %s", what)
	}
}

// latest is the job that was started last.
func (l *mcpLab) latest() *jobs.Job {
	l.t.Helper()
	j, err := l.m.jobs.Latest()
	if err != nil {
		l.t.Fatal(err)
	}
	return j
}

// idleJob is one that does nothing until the server ends.
func (l *mcpLab) idleJob() *job {
	l.t.Helper()
	j, err := l.m.jobs.Start(context.Background(), toolPlan, jobs.Spec{}, func(ctx context.Context, _ *jobs.Job) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if err != nil {
		l.t.Fatal(err)
	}
	return &job{Job: j}
}

type margs = map[string]any

func (l *mcpLab) call(tool string, in margs) (string, bool) {
	l.t.Helper()
	res, err := l.s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: in})
	if err != nil {
		l.t.Fatalf("%s: %v", tool, err)
	}
	b, _ := json.Marshal(res)
	return string(b), res.IsError
}

func into[T any](l *mcpLab, tool string, in margs) T {
	l.t.Helper()
	var out T
	res, err := l.s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: in})
	if err != nil || res.IsError {
		b, _ := json.Marshal(res)
		l.t.Fatalf("%s %v: %v %s", tool, in, err, b)
	}
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, &out); err != nil {
		l.t.Fatal(err)
	}
	return out
}

// code calls a tool that must fail with want, and returns the message.
func (l *mcpLab) code(want, tool string, in margs) string {
	l.t.Helper()
	res, err := l.s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: in})
	if err != nil {
		l.t.Fatalf("%s %v: %v", tool, in, err)
	}
	var got mcpError
	text := ""
	if len(res.Content) == 1 {
		text = res.Content[0].(*mcp.TextContent).Text
	}
	if !res.IsError || json.Unmarshal([]byte(text), &got) != nil || got.Code != want {
		l.t.Errorf("%s %v: want %s, got %.400s", tool, in, want, text)
	}
	return got.Message
}

func (l *mcpLab) until(what string, ok func(mcpJob) bool) mcpJob {
	l.t.Helper()
	for start := time.Now(); ; time.Sleep(5 * time.Millisecond) {
		j := into[mcpJob](l, toolStatus, nil)
		if ok(j) {
			return j
		}
		if time.Since(start) > patient {
			l.t.Fatalf("never %s: %+v", what, j)
		}
	}
}

// snapshot is every file and folder of the world with its content and time:
// a file made and removed again shows in its folder's time.
func (w *world) snapshot() string {
	w.t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(w.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Not d.Info: on Windows a listing gives a folder's time late.
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		var data []byte
		if !d.IsDir() {
			data, err = os.ReadFile(p)
		}
		fmt.Fprintf(&b, "%s %s %d %q\n", p, st.Mode(), st.ModTime().UnixNano(), data)
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return b.String()
}

var everyCall = []struct {
	tool string
	in   margs
}{
	{toolSetup, nil}, {toolList, nil}, {toolPlan, margs{"performer": "Ada"}}, {toolPlan, margs{"studio": "Solo", "library": "source"}},
	{toolPlan, margs{"performer": "Ada", "library": "destination"}}, {toolPlan, margs{"performer": "No such"}},
	{toolPreview, margs{"performer": "Ada"}}, {toolPreview, margs{"studio": "Net"}}, {toolPreview, margs{"performer": "No such"}},
	{toolPreSync, nil}, {toolPreReplan, margs{"performer": "Ada"}}, {toolPreReplan, nil}, {toolPreFlatten, nil}, {toolPreLinks, nil},
	{toolPreUnmatch, margs{"scenes": []string{"1"}}}, {toolPreUnmatch, margs{"scenes": []string{"999"}}}, {toolPreUndo, nil},
	{toolPreRestore, margs{"side": "source", "day": "2020-01-02"}}, {toolPreRestore, margs{"side": "destination", "day": "2020-01-02"}},
	{toolQuarantine, nil}, {toolStatus, nil}, {toolStatus, margs{"job": "1"}}, {toolStop, nil},
}

func TestMCPToolList(t *testing.T) {
	// Before the lab: on Windows its world changes the working folder.
	data, err := os.ReadFile("../../docs/mcp.md")
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile("mcp_errors.go")
	if err != nil {
		t.Fatal(err)
	}
	lab := newMCPLab(t, nil)
	res, err := lab.s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	network := map[string]bool{toolSetup: true, toolList: false, toolPlan: true, toolPreview: true, toolQuarantine: true, toolStatus: false, toolStop: false,
		toolPreSync: true, toolPreReplan: true, toolPreFlatten: true, toolPreLinks: true, toolPreUnmatch: true, toolPreUndo: true, toolPreRestore: true}
	doc := strings.ReplaceAll(string(data), "\r\n", "\n") // git on Windows
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		want, ok := network[tool.Name]
		a := tool.Annotations
		if !ok || !a.ReadOnlyHint || *a.DestructiveHint || *a.OpenWorldHint != want {
			t.Errorf("%s: %+v", tool.Name, a)
		}
	}
	slices.Sort(names)
	all := slices.Sorted(slices.Values(mcpToolNames))
	want := slices.DeleteFunc(slices.Clone(all), func(t string) bool { return changeGroup[t] != "" })
	if !slices.Equal(names, want) {
		t.Errorf("tools %v, want %v", names, want)
	}
	rows := func(heading string) []string {
		_, section, _ := strings.Cut(doc, "\n## "+heading+"\n")
		section, _, _ = strings.Cut(section, "\n## ")
		var out []string
		for _, m := range regexp.MustCompile("(?m)^\\| `([a-z_]+)` \\|").FindAllStringSubmatch(section, -1) {
			out = append(out, m[1])
		}
		slices.Sort(out)
		return out
	}
	if got := rows("What it can do"); !slices.Equal(got, all) {
		t.Errorf("docs/mcp.md has the tools %v, want %v", got, all)
	}
	codes := []string{codeInvalid, codeConfig, codeNotFound, codeBusy, codeLogin, codeServer, codeHost, codeList, codeBox, codeInterrupted, codeFailed, codeInternal, codePreview, codeUnfinished, codeChanged}
	slices.Sort(codes)
	if got := rows("Errors"); !slices.Equal(got, codes) {
		t.Errorf("docs/mcp.md has the codes %v, want %v", got, codes)
	}
	if n := len(regexp.MustCompile(`(?m)^\tcode\w+ += "`).FindAll(source, -1)); n != len(codes) {
		t.Errorf("%d codes, %d in this test", n, len(codes))
	}

	lab = newMCPLab(t, func(_ *mcpLab, c *mcpConfig) { c.disable = []string{toolPlan} })
	if res, err = lab.s.ListTools(context.Background(), nil); err != nil || len(res.Tools) != len(want)-1 {
		t.Errorf("--disable: %d tools, %v", len(res.Tools), err)
	}
	if _, _, err := newMCPServer(mcpConfig{cfg: lab.cfg, disable: []string{"nope"}}); err == nil {
		t.Error("an unknown tool in --disable must fail")
	}
}

func TestMCPChangesNothing(t *testing.T) {
	for _, hide := range []bool{false, true} {
		lab := newMCPLab(t, func(_ *mcpLab, c *mcpConfig) { c.showNames = !hide })
		// Folders a run would make are missing, and must stay so.
		before := lab.snapshot()
		for _, c := range everyCall {
			lab.call(c.tool, c.in)
		}
		if after := lab.snapshot(); after != before {
			t.Errorf("before\n%s\nafter\n%s", before, after)
		}
		if len(lab.src.Scanned)+len(lab.dst.Scanned) > 0 {
			t.Error("a server was made to scan")
		}
		lab.mu.Lock()
		for _, argv := range lab.ran {
			switch line := strings.Join(argv, " "); {
			case argv[0] == "ssh":
				if !strings.Contains(line, "-o StrictHostKeyChecking=yes -o UpdateHostKeys=no") || argv[len(argv)-1] != "true" {
					t.Errorf("a login that may change known_hosts: %s", line)
				}
			case argv[0] == "sh":
				if !strings.HasPrefix(argv[2], `if test -w "$1"; then echo yes`) && !strings.HasPrefix(argv[2], "a=$(getent") {
					t.Errorf("ran %s", line)
				}
			case !slices.Contains([]string{"rsync --version", "sha256sum /dev/null", "cat /proc/mdstat"}, line) &&
				!strings.HasSuffix(argv[0], "zpool") && !strings.HasSuffix(argv[0], "zfs"):
				t.Errorf("ran %s", line)
			}
		}
		lab.mu.Unlock()
	}
}

func TestMCPNeverTrustsANewHost(t *testing.T) {
	lab := newMCPLab(t, func(_ *mcpLab, c *mcpConfig) {
		c.cfg.Source.SSH.AcceptNewHostKey, c.cfg.Destination.SSH.AcceptNewHostKey = true, true
	})
	lab.call(toolSetup, nil)
	lab.call(toolQuarantine, nil)
	lab.mu.Lock()
	defer lab.mu.Unlock()
	if len(lab.dialled) != 4 || slices.ContainsFunc(lab.dialled, func(s config.SSH) bool { return s.AcceptNewHostKey }) {
		t.Errorf("dialled %+v", lab.dialled)
	}
}

func TestMCPSetup(t *testing.T) {
	lab := newMCPLab(t, nil)
	got := into[mcpSetup](lab, toolSetup, nil)
	if !got.OK || got.Failed != 0 || len(got.Checks) < 25 || got.Checks[0].Name != "journal" {
		t.Errorf("%+v", got)
	}
	lab.srcH.down = true
	lab.write("journal/run-20200101T000000.jsonl", "{}\n")
	got = into[mcpSetup](lab, toolSetup, nil)
	if got.OK || got.Failed != 1 || got.Warned != 1 || !strings.Contains(got.Checks[0].Detail, "apograph undo") {
		t.Errorf("%+v", got)
	}
	i := slices.IndexFunc(got.Checks, func(c mcpCheck) bool { return c.Side == "source" && c.Name == "ssh" })
	if !strings.Contains(got.Checks[i].Detail, "connection is down") {
		t.Errorf("%+v", got.Checks[i])
	}
}

func TestMCPList(t *testing.T) {
	lab := newMCPLab(t, nil)
	got := into[mcpList](lab, toolList, nil)
	if got.Total != 3 || got.Entries[0].Name != "Ada" || got.Entries[1].Kind != "studio" || got.Entries[1].Except[0] != "Bob" ||
		got.Entries[2].Fallback != "Ada" || !strings.HasPrefix(got.Entries[2].ID, "3-") {
		t.Errorf("%+v", got)
	}
	// An id stays with its entry when the list changes.
	solo := got.Entries[1].ID
	lab.write("list.yaml", "- studio: Solo\n")
	if j := into[mcpJob](lab, toolPlan, margs{"entry": solo}); j.Plan == nil || j.Plan.Files != 2 || !strings.HasPrefix(j.Plan.Entry, "1-") {
		t.Errorf("%+v", j)
	}
	lab.code(codeNotFound, toolPlan, margs{"entry": got.Entries[0].ID})
	lab.write("list.yaml", "- neither: x\n")
	lab.code(codeList, toolList, nil)
	if err := os.Remove(path.Join(lab.dir, "list.yaml")); err != nil {
		t.Fatal(err)
	}
	if got := into[mcpList](lab, toolList, nil); got.Total != 0 || got.Entries == nil {
		t.Errorf("no list: %+v", got)
	}
	lab.m.cfg.List = ""
	lab.code(codeConfig, toolList, nil)
}

func TestMCPPlan(t *testing.T) {
	lab := newMCPLab(t, nil)
	j := into[mcpJob](lab, toolPlan, margs{"performer": "Ada"})
	p := j.Plan
	if j.State != "finished" || p == nil || p.Files != 3 || p.Scenes != 3 || p.Unidentified != 1 || p.Library != "source" ||
		p.Notes["unidentified:no-studio"] != 1 || j.Note == "" || p.Root != path.Join(lab.dir, "curated/videos") {
		t.Fatalf("%+v %+v", j, p)
	}
	if p.Rows[0].To != "Ada/_unidentified/Videos/loose/three.mp4" || "videos/"+p.Rows[1].To != placedOne ||
		p.Rows[1].From != path.Join(lab.dir, "catchall/Videos/Solo/one.mp4") || len(p.Folders) != 3 {
		t.Errorf("%+v", p)
	}
	// The list's excludes count for an entry, as they do for a sync.
	entry := into[mcpList](lab, toolList, nil).Entries[1].ID
	if j := into[mcpJob](lab, toolPlan, margs{"entry": entry}); j.Plan.Files != 0 || j.Plan.Rows == nil {
		t.Errorf("%+v", j.Plan)
	}
	if j := into[mcpJob](lab, toolPlan, margs{"studio": "Net"}); j.Plan.Files != 2 {
		t.Errorf("%+v", j.Plan)
	}
	lab.code(codeNotFound, toolPlan, margs{"performer": "No such"})
	lab.code(codeNotFound, toolPlan, margs{"performer": "Ada", "library": "destination"})
	lab.m.cfg.Layout.DestRoot = ""
	lab.code(codeConfig, toolPlan, margs{"performer": "Ada"})
}

// What is on the destination under its name already stays.
func TestMCPPlanOfTheDestination(t *testing.T) {
	lab := newMCPLab(t, nil)
	studio := lab.dst.AddStudio("Solo", "")
	ada := lab.dst.AddPerformer("Ada", "FEMALE")
	for _, f := range []string{"Solo/2021/2021-05-06 - Ada - One.mp4", "old.mp4"} {
		title := "One"
		if f == "old.mp4" {
			title = "Two"
		}
		lab.dst.AddScene(server.Scene{Title: title, Date: "2021-05-06", Files: []server.File{{Path: "/media/videos/" + f, Size: 9}}}, studio, []string{ada}, nil)
	}
	j := into[mcpJob](lab, toolPlan, margs{"performer": "Ada", "library": "destination"})
	if j.Plan.Files != 2 || j.Plan.Changing != 1 || !j.Plan.Rows[0].Stays || j.Plan.Rows[1].Stays || j.Note != "" {
		t.Errorf("%+v", j.Plan)
	}
}

func TestMCPQuarantine(t *testing.T) {
	lab := newMCPLab(t, nil)
	j := into[mcpJob](lab, toolQuarantine, nil)
	q := j.Quarantine
	if q == nil || len(q.Sides) != 2 || q.KeepDays != 14 || len(q.Days) != 2 || !q.Days[0].Due || q.Days[1].Due ||
		q.Sides[0].Due != 1 || q.Sides[0].Size != "5 B" || q.Sides[1].Due != 0 || q.Sides[1].Folder != path.Join(lab.dir, "curated/.quarantine") {
		t.Errorf("%+v", q)
	}
	// One host offline leaves the other's answer.
	lab.srcH.down = true
	q = into[mcpJob](lab, toolQuarantine, nil).Quarantine
	if q.Sides[0].Error == nil || q.Sides[0].Error.Code != codeHost || q.Sides[1].Error != nil || q.Sides[1].Files != 1 {
		t.Errorf("%+v", q)
	}
	lab.m.cfg.Quarantine = config.Quarantine{}
	lab.code(codeConfig, toolQuarantine, nil)
}

func TestMCPBadArguments(t *testing.T) {
	lab := newMCPLab(t, allow(config.MCPGroups...))
	for _, name := range mcpToolNames {
		if msg := lab.code(codeInvalid, name, margs{"surprise-marker": 1}); strings.Contains(msg, "marker") {
			t.Errorf("%s quotes the argument: %s", name, msg)
		}
	}
	for _, c := range []struct {
		tool string
		in   margs
	}{
		{toolPlan, nil}, {toolPlan, margs{"performer": "Ada", "studio": "Solo"}}, {toolPlan, margs{"performer": "Ada", "library": "/etc"}},
		{toolPlan, margs{"performer": strings.Repeat("a", 100_000)}}, {toolPlan, margs{"Performer": "Ada"}}, {toolPlan, margs{"performer": 5}},
		{toolPlan, margs{"performer": nil}}, {toolPlan, margs{"performer": []string{"Ada"}}},
		{toolList, margs{"offset": -1}}, {toolList, margs{"offset": "x"}}, {toolList, margs{"offset": 1e30}}, {toolList, margs{"offset": 1.5}},
		{toolStatus, margs{"offset": -1}}, {toolStatus, margs{"wait_seconds": -1}},
		{toolPreUnmatch, nil}, {toolPreUnmatch, margs{"scenes": []string{}}}, {toolPreUnmatch, margs{"scenes": []string{"1", "1"}}},
		{toolPreUnmatch, margs{"scenes": []string{"--all"}}}, {toolPreUnmatch, margs{"scenes": []string{"1; rm x"}}},
		{toolPreUnmatch, margs{"scenes": strings.Split(strings.Repeat("7,", 60), ",")}},
		{toolPreRestore, margs{"day": "2020-01-02"}}, {toolPreRestore, margs{"side": "source", "day": ".."}},
		{toolPreRestore, margs{"side": "source", "day": "2020-01-02/../.."}}, {toolPreRestore, margs{"side": "source", "day": "2020-01-02", "path": "x"}},
		{toolRun, nil}, {toolUndo, nil}, {toolUndo, margs{"preview_id": "x", "only": []int{1}}},
		{toolListAdd, nil}, {toolListAdd, margs{"performer": "A", "studio": "B"}}, {toolListAdd, margs{"performer": " A"}},
		{toolListAdd, margs{"performer": "A\n- studio: B"}}, {toolListAdd, margs{"performer": "A\u202eB"}}, {toolListAdd, margs{"performer": strings.Repeat("a", 400)}},
	} {
		lab.code(codeInvalid, c.tool, c.in)
	}
	lab.code(codeNotFound, toolStatus, nil)
	lab.code(codeNotFound, toolStop, margs{"job": "9"})
	for _, id := range []string{"x", "-", "1-", "../..", strings.Repeat("9", 900)} {
		lab.code(codeNotFound, toolPlan, margs{"entry": id})
	}
	if got := into[mcpList](lab, toolList, margs{"offset": 1 << 40}); len(got.Entries) != 0 || got.Total != 3 {
		t.Errorf("%+v", got)
	}
}

// slow makes every read of a server wait for its context, and says when
// one does.
func slow(lab *mcpLab) (waiting chan struct{}) {
	waiting = make(chan struct{})
	var once sync.Once
	lab.before = func(ctx context.Context) error {
		server.Step(ctx, 40, 100)
		once.Do(func() { close(waiting) })
		<-ctx.Done()
		return ctx.Err()
	}
	return waiting
}

func TestMCPLongJob(t *testing.T) {
	var waiting chan struct{}
	lab := newMCPLab(t, func(l *mcpLab, c *mcpConfig) { waiting, c.wait = slow(l), 10*time.Millisecond })
	j := into[mcpJob](lab, toolPlan, margs{"performer": "Ada"})
	if j.State != "running" || !strings.HasSuffix(j.Job, "-1") {
		t.Fatalf("%+v", j)
	}
	first := j.Job
	waitFor(t, "the read", waiting)
	lab.until("40 of 100", func(j mcpJob) bool { return j.Doing == "reading scenes from the source: 40 of 100" })
	for _, tool := range []string{toolQuarantine, toolPlan} {
		in := margs{}
		if tool == toolPlan {
			in["performer"] = "Ada"
		}
		lab.code(codeBusy, tool, in)
	}
	if got := into[mcpList](lab, toolList, nil); got.Total != 3 {
		t.Error("the list waits for the job")
	}
	if j := into[mcpJob](lab, toolStop, nil); j.State != "stopped" || j.Error != nil || j.Plan != nil {
		t.Errorf("%+v", j)
	}
	// Stopped, it makes room for the next.
	if j := into[mcpJob](lab, toolQuarantine, nil); !strings.HasSuffix(j.Job, "-2") {
		t.Errorf("%+v", j)
	}
	lab.until("finished", func(j mcpJob) bool { return j.State == "finished" && j.Quarantine != nil })
	if j := into[mcpJob](lab, toolStatus, margs{"job": first}); j.State != "stopped" {
		t.Errorf("%+v", j)
	}
}

func TestMCPCancelledCallStopsItsJob(t *testing.T) {
	var waiting chan struct{}
	lab := newMCPLab(t, func(l *mcpLab, _ *mcpConfig) { waiting = slow(l) })
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-waiting; cancel() }()
	if _, err := lab.s.CallTool(ctx, &mcp.CallToolParams{Name: toolPlan, Arguments: margs{"performer": "Ada"}}); err == nil {
		t.Error("the call was not cancelled")
	}
	lab.until("stopped", func(j mcpJob) bool { return j.State == "stopped" })
}

// Work that heeds nothing shows as told to stop, and does not keep the
// server alive when the app closes.
func TestMCPJobThatHeedsNothing(t *testing.T) {
	lab := newMCPLab(t, nil)
	release, entered := make(chan struct{}), make(chan struct{})
	j, err := lab.m.jobs.Start(context.Background(), toolPlan, jobs.Spec{}, func(context.Context, *jobs.Job) (any, error) {
		close(entered)
		<-release
		return nil, context.Canceled
	})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the job", entered)
	lab.m.jobs.Stop(j)
	if j := into[mcpJob](lab, toolStatus, nil); j.State != "stopping" || j.Doing != "starting" {
		t.Errorf("%+v", j)
	}
	waitFor(t, "the end", lab.m.close())
	if j.View().State.Final() {
		t.Error("the job had ended")
	}
	close(release)
}

// An id from before the app was restarted names no job of the new server.
func TestMCPJobIDsOfAnEarlierServer(t *testing.T) {
	w := newWorld(t)
	old := into[mcpJob](newMCPLabIn(w, nil), toolPlan, margs{"performer": "Ada"}).Job
	lab := newMCPLabIn(w, nil)
	into[mcpJob](lab, toolPlan, margs{"performer": "Ada"})
	lab.code(codeNotFound, toolStatus, margs{"job": old})
}

// A host that takes the connection and then says nothing: stopping closes
// the connection, which frees whoever waits for an answer.
func TestMCPSilentHost(t *testing.T) {
	lab := newMCPLab(t, func(l *mcpLab, c *mcpConfig) { l.silent, c.wait = true, 10*time.Millisecond })
	if j := into[mcpJob](lab, toolQuarantine, nil); j.State != "running" {
		t.Fatalf("%+v", j)
	}
	for start := time.Now(); lab.dirs.Load() < 2; time.Sleep(time.Millisecond) {
		if time.Since(start) > patient {
			t.Fatal("the hosts were not asked")
		}
	}
	if j := into[mcpJob](lab, toolStop, nil); j.State != "stopped" {
		t.Errorf("%+v", j)
	}
}

// A dial that heeds no context, as a hung ssh-agent's, is given up all the
// same, and the check still says what it knows.
func TestMCPSetupWithASilentSide(t *testing.T) {
	release, entered := make(chan struct{}), make(chan struct{}, 2)
	lab := newMCPLab(t, func(l *mcpLab, c *mcpConfig) {
		c.look = 100 * time.Millisecond
		l.dialHost = func(context.Context) error { entered <- struct{}{}; <-release; return errors.New("too late") }
	})
	got := into[mcpSetup](lab, toolSetup, nil)
	var said []string
	for _, c := range got.Checks {
		said = append(said, c.Side+" "+c.Name+" "+c.Status)
		if c.Name == "ssh" && !strings.Contains(c.Detail, "no answer in time") {
			t.Errorf("%+v", c)
		}
	}
	want := []string{"local journal ok", "source server ok", "source ssh fail", "destination server ok", "destination ssh fail"}
	if !slices.Equal(said, want) || got.OK {
		t.Errorf("%v", said)
	}
	waitFor(t, "one dial", entered)
	waitFor(t, "the other dial", entered)
	close(release)
}

// A server that heeds no context at all.
func TestMCPSetupGivesUp(t *testing.T) {
	release, entered := make(chan struct{}), make(chan struct{}, 2)
	lab := newMCPLab(t, func(l *mcpLab, c *mcpConfig) {
		c.look, c.spare = 50*time.Millisecond, 50*time.Millisecond
		l.before = func(context.Context) error { entered <- struct{}{}; <-release; return nil }
	})
	done := make(chan mcpSetup, 1)
	go func() { done <- into[mcpSetup](lab, toolSetup, nil) }()
	waitFor(t, "a check", entered)
	lab.code(codeBusy, toolSetup, nil)
	select {
	case got := <-done:
		if got.OK || got.Failed != 2 || len(got.Checks) != 3 {
			t.Errorf("%+v", got)
		}
	case <-time.After(patient):
		t.Error("it hangs with the server")
	}
	lab.code(codeBusy, toolSetup, nil) // the first ones still wait
	close(release)
}

func TestMCPPanics(t *testing.T) {
	const marker = "marker-panic"
	for _, hide := range []bool{false, true} {
		lab := newMCPLab(t, func(_ *mcpLab, c *mcpConfig) { c.showNames = !hide })
		lab.before = func(context.Context) error { panic(marker) }
		all := lab.code(codeInternal, toolPlan, margs{"performer": "Ada"})
		setup, _ := lab.call(toolSetup, nil)
		lab.srcH.before = func() error { panic(marker) }
		q, _ := lab.call(toolQuarantine, nil)
		lab.dialHost = func(context.Context) error { panic(marker) }
		q2, _ := lab.call(toolQuarantine, nil)
		if all += setup + q + q2; strings.Contains(all, marker) || !strings.Contains(q, `"code":"internal"`) || !strings.Contains(q2, `"code":"internal"`) {
			t.Errorf("%s", all)
		}
		if strings.Contains(lab.stderr.String(), marker) == hide {
			t.Errorf("hide names %v, stderr %q", hide, lab.stderr)
		}
		lab.srcH.before, lab.dialHost, lab.before = nil, nil, nil
		if j := into[mcpJob](lab, toolPlan, margs{"performer": "Ada"}); j.State != "finished" {
			t.Errorf("after a panic: %+v", j)
		}
	}
}

func TestMCPProgress(t *testing.T) {
	old := mcpTick
	mcpTick = time.Millisecond
	t.Cleanup(func() { mcpTick = old })
	var waiting chan struct{}
	lab := newMCPLab(t, func(l *mcpLab, _ *mcpConfig) { waiting = slow(l) })
	heard := make(chan *mcp.ProgressNotificationParams, 1000)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := lab.server.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) {
			select {
			case heard <- r.Params:
			default:
			}
		},
	}).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	go func() {
		p := &mcp.CallToolParams{Name: toolPlan, Arguments: margs{"performer": "Ada"}}
		p.SetProgressToken("x")
		_, _ = cs.CallTool(context.Background(), p)
	}()
	waitFor(t, "the read", waiting)
	last := 0.0
	timeout := time.After(patient)
	for {
		select {
		case p := <-heard:
			if p.Progress <= last {
				t.Fatalf("progress went from %v to %v", last, p.Progress)
			}
			last = p.Progress
			if p.Message == "reading scenes from the source: 40 of 100" {
				lab.call(toolStop, nil)
				return
			}
		case <-timeout:
			t.Fatal("no progress")
		}
	}
}

func TestMCPTwoAtOnce(t *testing.T) {
	lab := newMCPLab(t, nil)
	var wg sync.WaitGroup
	var ran, busy atomic.Int32
	for range 6 {
		wg.Go(func() {
			text, failed := lab.call(toolPlan, margs{"performer": "Ada"})
			switch {
			case !failed:
				ran.Add(1)
			case strings.Contains(text, codeBusy):
				busy.Add(1)
			}
			lab.call(toolList, nil)
			lab.call(toolSetup, nil)
			lab.call(toolStatus, nil)
		})
	}
	wg.Wait()
	if ran.Load() == 0 || ran.Load()+busy.Load() != 6 {
		t.Errorf("%d ran, %d busy", ran.Load(), busy.Load())
	}
}

func TestMCPAnswersStayShort(t *testing.T) {
	lab := newMCPLab(t, nil)
	long := strings.Repeat("<é&", 110)
	var b strings.Builder
	for i := range 120 {
		if i < 25 {
			fmt.Fprintf(&b, "- performer: \"%d %s\"\n  exclude_studios: [%s]\n", i, long, strings.TrimSuffix(strings.Repeat("\""+long+"\", ", mcpNames+1), ", "))
		}
		lab.addSource(fmt.Sprintf("many/%03d.mp4", i), server.Scene{Title: fmt.Sprint(i, " ", long), Date: "2020-01-01"}, lab.src.AddStudio(fmt.Sprint(i, long), ""))
	}
	lab.write("list.yaml", b.String())
	for i := range 300 {
		lab.write(fmt.Sprintf("catchall/.quarantine/%d/x.mp4", 20000101+i), "x")
		lab.write(fmt.Sprintf("catchall/.quarantine/2001-%02d-%02d/x.mp4", i/28+1, i%28+1), "x")
	}
	for _, c := range everyCall {
		if text, _ := lab.call(c.tool, c.in); len(text) > 6*mcpAnswer {
			t.Errorf("%s answers with %d bytes", c.tool, len(text))
		}
	}
	// Every part together is everything, once.
	seen := map[string]bool{}
	for offset, parts := 0, 0; ; parts++ {
		got := into[mcpList](lab, toolList, margs{"offset": offset})
		for _, e := range got.Entries {
			seen[e.ID] = true
		}
		if offset = got.NextOffset; offset == 0 {
			break
		} else if parts > 25 {
			t.Fatal("it never ends")
		}
	}
	if len(seen) != 25 {
		t.Errorf("%d entries", len(seen))
	}
	j := into[mcpJob](lab, toolPlan, margs{"performer": "Ada"})
	scenes, first := map[string]bool{}, j.Plan
	for {
		for _, r := range j.Plan.Rows {
			scenes[r.Scene] = true
		}
		if j.NextOffset == 0 {
			break
		}
		j = into[mcpJob](lab, toolStatus, margs{"offset": j.NextOffset})
	}
	if len(scenes) != 123 || first.Files != 123 || first.MoreFolders+len(first.Folders) < 120 {
		t.Errorf("%d scenes of %d, %d folders and %d", len(scenes), first.Files, len(first.Folders), first.MoreFolders)
	}
	q := into[mcpJob](lab, toolQuarantine, nil)
	if len(q.Quarantine.Days) != mcpRows || q.NextOffset != mcpRows || q.Quarantine.Sides[0].Days < 300 {
		t.Errorf("%d days, next %d", len(q.Quarantine.Days), q.NextOffset)
	}
}

func TestMCPHidesNames(t *testing.T) {
	const marker = "Zorblat"
	lab := newMCPLab(t, func(l *mcpLab, c *mcpConfig) {
		c.showNames = false
		studio := l.src.AddStudio(marker+" Studio", "")
		l.woman = l.src.AddPerformer(marker+" Woman", "FEMALE")
		l.addSource(marker+"/x.mp4", server.Scene{Title: marker + " Title", Date: "2020-01-01", Code: marker}, studio)
		l.addSource(marker+"/y.mp4", server.Scene{Title: marker + " Title"}, "")
		l.write("list.yaml", "- performer: "+marker+" Woman\n  fallback: "+marker+"\n  exclude_studios: ["+marker+"]\n")
		l.write("catchall/.quarantine/2020-01-02/"+marker+".mp4", "x")
		l.write("journal/run-"+marker+".jsonl", "{}")
		l.write("curated/incoming/"+markerName, `{"host":"`+marker+`","command":"run --performer `+marker+`"}`)
		c.cfg.Layout.DestRoot += "/" + marker
		c.cfg.Quarantine.Dir = path.Join(l.dir, "catchall/.quarantine")
		c.cfg.Layout.Dated = c.cfg.Layout.Undated
	})
	home := path.Base(path.Dir(lab.dir)) // the last part, "001", can be in an id by chance
	var all strings.Builder
	call := func(tool string, in margs) {
		text, _ := lab.call(tool, in)
		all.WriteString(tool + " " + text + "\n")
	}
	entry := into[mcpList](lab, toolList, nil).Entries[0]
	if entry.Excluded != 1 || entry.Kind != "performer" {
		t.Errorf("%+v", entry)
	}
	every := func() {
		for _, c := range everyCall {
			call(c.tool, c.in)
		}
		call(toolPlan, margs{"entry": entry.ID})
		call(toolPreview, margs{"entry": entry.ID})
	}
	every()
	j := into[mcpJob](lab, toolPlan, margs{"entry": entry.ID})
	if j.Plan.Files != 2 || j.Plan.Unidentified != 1 || j.Plan.Rows[0].Scene == "" || j.Plan.Rows[0].Notes[0] != "unidentified:no-studio" {
		t.Errorf("hidden and useless: %+v", j.Plan)
	}
	setup := into[mcpSetup](lab, toolSetup, nil)
	if !strings.Contains(fmt.Sprint(setup.Checks), "iB free") || setup.Warned == 0 {
		t.Errorf("%+v", setup)
	}

	// Errors quote names more than anything.
	lab.before = func(context.Context) error { return errors.New("no scene " + marker + " in " + lab.dir) }
	every()
	lab.before = nil
	lab.srcH.before = func() error { return errors.New("cannot read " + marker + " in " + lab.dir) }
	lab.dstH.before = lab.srcH.before
	every()
	lab.dialHost = func(context.Context) error { return errors.New("dial " + marker) }
	lab.dialServer = func(string) error { return errors.New("dial " + marker) }
	every()
	lab.write("list.yaml", "- performer: "+marker+"\n- performer: "+marker+"\n")
	every()
	lab.m.cfg.Source.Paths = map[string]string{"/" + marker: "/" + marker}
	every()
	for _, secret := range []string{marker, strings.ToLower(marker), home, "Ada", "Solo", "Bob", ".mp4", files.OshashBytes([]byte(clip(marker + "/x.mp4")))} {
		if i := strings.Index(all.String(), secret); i >= 0 {
			t.Errorf("%q leaked: …%s", secret, all.String()[max(0, i-300):min(all.Len(), i+100)])
		}
		if strings.Contains(lab.stderr.String(), secret) {
			t.Errorf("%q on stderr", secret)
		}
	}
}

// Every detail doctor can give has a wording of its own without --show-names.
func TestMCPPlainDetails(t *testing.T) {
	src, err := os.ReadFile("../doctor/doctor.go")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"run marker"}
	for _, m := range regexp.MustCompile(`(?:Name: |add\()"([a-z0-9 ]+)"`).FindAllStringSubmatch(string(src), -1) {
		names = append(names, m[1])
	}
	if len(names) < 15 {
		t.Fatalf("found only %q", names)
	}
	for _, name := range names {
		for _, st := range []doctor.Status{doctor.OK, doctor.Skip, doctor.Warn, doctor.Fail} {
			got := plainDetail(doctor.Check{Name: name, Status: st, Detail: "/marker"})
			if strings.Contains(got, "marker") && name != "latency" {
				t.Errorf("%s %s: %s", name, st, got)
			}
			if name != "ssh" && (st == doctor.Warn || st == doctor.Fail) && strings.Contains(got, "it needs a look;") {
				t.Errorf("%s has no wording", name)
			}
		}
	}
}

// secretive gives the config every kind of secret and SSH detail.
func secretive(t *testing.T, c *mcpConfig) {
	t.Setenv("ZORBLAT_PASSWORD", `zorb"er/pass word`)
	dir := t.TempDir()
	key := filepath.Join(dir, "box-key-file")
	if err := os.WriteFile(key, []byte("zorblat-box-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, d := &c.cfg.Source, &c.cfg.Destination
	s.Server = config.Server{Kind: "stash", URL: "http://url-user:zorblat-url-pass@media.zorblat-host.test:9999/?apikey=zorblat-query", APIKey: "zorblat-api-key-0123456789"}
	d.Server = config.Server{Kind: "cove", URL: "http://192.0.2.8:5000", Username: "zorblat-login", PasswordEnv: "ZORBLAT_PASSWORD"}
	s.SSH.User, s.SSH.Key, s.SSH.KnownHosts = "zorblat-user", "/keys/zorblat-key-file", "/keys/zorblat-known"
	d.SSH.User, d.SSH.Direct, d.SSH.Port = "zorblat-user2", "zorblat-direct:2222", 2222
	c.cfg.Copy.Key = "/root/zorblat-copy-key"
	c.cfg.Identify.StashBoxes = []config.StashBox{{Endpoint: "https://box.test/graphql", APIKeyFile: key}}
}

func TestMCPNeverShowsSecrets(t *testing.T) {
	said := `refused zorblat-api-key-0123456789 and zorb"er/pass word, zorb%22er%2Fpass+word, zorb\"er/pass word, zorblat-box-key at ` +
		`http://url-user:zorblat-url-pass@media.zorblat-host.test:9999/?apikey=zorblat-query, dial tcp 192.0.2.8:5000 [2001:db8::7%eth0]:22, ` +
		`zorblat-user@source.test:22 and zorblat-user2@zorblat-direct: Permission denied for user zorblat-user, key /keys/zorblat-key-file, /keys/zorblat-known, ` +
		`Load key "/root/zorblat-copy-key", /home/someone/.ssh/zorblat-id, SHA256:zorblat0123456789, zorblat-login`
	lab := newMCPLab(t, func(_ *mcpLab, c *mcpConfig) { secretive(t, c) })
	lab.src.AddScene(server.Scene{Title: "of zorblat-api-key-0123456789", Date: "2020-01-01", Files: []server.File{{Path: "/media/zorblat-box-key.mp4", Size: 1}}},
		lab.solo, []string{lab.woman}, nil)
	var all strings.Builder
	every := func() {
		for _, c := range everyCall {
			text, _ := lab.call(c.tool, c.in)
			all.WriteString(c.tool + " " + text + "\n")
		}
	}
	every()
	lab.before = func(context.Context) error { return errors.New(said) }
	every()
	lab.before = nil
	lab.srcH.before = func() error { return errors.New(said) }
	every()
	lab.dialServer = func(string) error { return errors.New(said) }
	lab.dialHost = func(context.Context) error { return errors.New(said) }
	every()
	lab.dialServer = func(string) error { panic(said) }
	every()
	text := all.String()
	for _, secret := range []string{"zorblat", "zorb", "pass word", "url-user", "192.0.2.8", "2001:db8", "source.test", "destination.test", "nas@fake"} {
		if i := strings.Index(text, secret); i >= 0 {
			t.Errorf("%q leaked: …%s", secret, text[max(0, i-300):min(len(text), i+100)])
		}
		if secret != "destination.test" && strings.Contains(lab.stderr.String(), secret) {
			t.Errorf("%q on stderr: %s", secret, lab.stderr)
		}
	}
	if !strings.Contains(text, "refused [hidden]") || !strings.Contains(lab.stderr.String(), "refused [hidden]") {
		t.Error("the errors themselves are gone")
	}
}

// The client libraries cut what a server answers, maybe through a key.
func TestMCPNeverShowsHalfAKey(t *testing.T) {
	const key = "QzQz-zorblat-key-ZqZq"
	open := openServer
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		for cut := range 40 {
			_, _ = io.WriteString(w, strings.Repeat("x", 100-cut)+key)
		}
		_, _ = io.WriteString(w, strings.Repeat(key, 200))
	}))
	defer ts.Close()
	lab := newMCPLab(t, func(_ *mcpLab, c *mcpConfig) {
		c.cfg.Source.Server = config.Server{Kind: "stash", URL: ts.URL, APIKey: key}
		c.cfg.Destination.Server = config.Server{Kind: "cove", URL: ts.URL, APIKey: key}
	})
	dialServer = open
	text, _ := lab.call(toolSetup, nil)
	text += lab.code(codeServer, toolPlan, margs{"performer": "Ada"}) + lab.code(codeServer, toolPlan, margs{"performer": "Ada", "library": "destination"})
	if strings.Contains(text, "QzQ") || strings.Contains(text, "qZq") || strings.Contains(text, "zorblat") || !strings.Contains(text, "HTTP 500") {
		t.Errorf("%s", text)
	}
	// And our own limit cuts only what is clean.
	for pad := range 40 {
		if got := lab.m.text(strings.Repeat("x", mcpText-pad)+key, mcpText); strings.Contains(got, "Q") {
			t.Fatalf("%s", got)
		}
	}
}

// A key that is an error code, or part of one, must not change it.
func TestMCPCodesAreFixed(t *testing.T) {
	lab := newMCPLab(t, func(_ *mcpLab, c *mcpConfig) {
		c.cfg.Source.Server.APIKey, c.cfg.Destination.Server.Password = "unavailable", "failed"
		c.cfg.Source.SSH.User, c.cfg.Destination.SSH.Host = "ok", "source"
	})
	lab.dialServer = func(string) error { return errors.New("it is unavailable") }
	if msg := lab.code(codeServer, toolPlan, margs{"performer": "Ada"}); !strings.HasSuffix(msg, "it is "+hidden) {
		t.Errorf("%s", msg)
	}
	setup := into[mcpSetup](lab, toolSetup, nil)
	if i := slices.IndexFunc(setup.Checks, func(c mcpCheck) bool { return c.Side == "source" && c.Status == "fail" }); i < 0 {
		t.Errorf("%+v", setup)
	}
}

func TestMCPLoginRefused(t *testing.T) {
	lab := newMCPLab(t, func(_ *mcpLab, c *mcpConfig) { c.showNames = false })
	lab.dialServer = func(string) error { return fmt.Errorf("source server: %w", config.ErrNoCredentials) }
	if msg := lab.code(codeLogin, toolPlan, margs{"performer": "Ada"}); !strings.Contains(msg, "source") {
		t.Errorf("%s", msg)
	}
}

func TestMCPStashBoxFails(t *testing.T) {
	lab := newMCPLab(t, func(_ *mcpLab, c *mcpConfig) {
		ts := httptest.NewServer(http.NotFoundHandler())
		ts.Close()
		c.cfg.Layout.DuplicatesBox = ts.URL
		c.cfg.Identify.StashBoxes = []config.StashBox{{Endpoint: ts.URL, APIKey: "k"}}
	})
	for i := range 2 {
		lab.src.AddScene(server.Scene{Title: "Copy", Date: "2020-01-01", StashIDs: []server.StashID{{Endpoint: lab.cfg.Layout.DuplicatesBox, ID: "same"}},
			Files: []server.File{{Path: fmt.Sprintf("/media/Videos/copy%d.mp4", i), Size: 1, Duration: 9}}}, lab.solo, []string{lab.woman}, nil)
	}
	lab.code(codeBox, toolPlan, margs{"performer": "Ada"})
	lab.m.cfg.Source.Paths = map[string]string{"/elsewhere": "/elsewhere"}
	lab.code(codeFailed, toolPlan, margs{"performer": "Ada"})
}

func TestMCPScrub(t *testing.T) {
	var s scrubber
	s.secret("abc", "longer-secret", "longer-secret-still")
	s.host("nas")
	s.place("root", "")
	s.home = "/home/someone"
	for in, want := range map[string]string{
		"abc abc abcd":                     "[hidden] [hidden] abcd",
		"longer-secret-still":              "[hidden]",
		"nas:22, NAS.lan:22 and my-nas":    "[hidden], [hidden] and my-nas",
		"/share/nas/x on nas":              "/share/nas/x on [hidden]",
		"http://nas:9999/graphql":          "http://[hidden]/graphql",
		"root@nas: no":                     "[hidden]@[hidden]: no",
		"scrub in progress, 05:12:33 left": "scrub in progress, 05:12:33 left",
		"fe80::1%eth0 and [::1]:22":        "[hidden] and [hidden]",
		"v0.32.1 at 10.1.2.3:22.":          "v0.32.1 at [hidden].",
		"/home/someone/.ssh/id_x: no":      "[hidden]: no",
		"/home/someone/list.yaml":          "~/list.yaml",
		`C:\Users\x\.ssh\id: no`:           "C:[hidden]: no",
		"http://u:p@h.test/x?key=v&z=1 .":  "http://h.test/x .",
	} {
		if got := s.all(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := s.value("/share/nas/10.1.2.3 abc"); got != "/share/nas/10.1.2.3 [hidden]" {
		t.Errorf("%q", got)
	}
}

const hello = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
`

// A call that heeds nothing does not keep the server alive.
func TestMCPEndsWithAStuckCall(t *testing.T) {
	lab := newMCPLab(t, nil)
	s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	entered, forever := make(chan struct{}), make(chan struct{})
	defer close(forever)
	mcp.AddTool(s, &mcp.Tool{Name: "stuck"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		close(entered)
		<-forever
		return nil, nil, nil
	})
	in, typed := io.Pipe()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		if err := lab.m.serve(context.Background(), s, in, io.Discard); err != nil {
			t.Error(err)
		}
	}()
	_, _ = io.WriteString(typed, hello+`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"stuck","arguments":{}}}`+"\n")
	waitFor(t, "the call", entered)
	_ = typed.Close()
	waitFor(t, "the server's end", ended)
	if _, err := lab.m.jobs.Start(context.Background(), toolPlan, jobs.Spec{}, nil); !errors.Is(err, jobs.ErrClosed) {
		t.Errorf("jobs were not stopped: %v", err)
	}
}

// child runs `apograph mcp` as a process of its own.
func child(t *testing.T, cfg string, flags ...string) (*exec.Cmd, io.WriteCloser, *bufio.Scanner, *syncBuffer) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMCPOverStdio$")
	cmd.Env = append(os.Environ(), "APOGRAPH_MCP_CHILD="+strings.Join(append([]string{"-c", cfg, "mcp"}, flags...), "\n"))
	stderr := &syncBuffer{}
	cmd.Stderr = stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	sc := bufio.NewScanner(out)
	sc.Buffer(nil, 1<<20)
	return cmd, in, sc, stderr
}

// The command itself: nothing but protocol on stdout, and it ends with its
// input, though a plan waits for a server that never answers.
func TestMCPOverStdio(t *testing.T) {
	if args := os.Getenv("APOGRAPH_MCP_CHILD"); args != "" {
		root := NewRootCmd("test", "", "")
		root.SetArgs(strings.Split(args, "\n"))
		if root.Execute() != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	w := newWorld(t)
	w.write("list.yaml", "- performer: Ada\n")
	asked, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		once.Do(func() { close(asked) })
		<-release
	}))
	defer ts.Close()
	defer close(release)
	w.set("http://source.test", ts.URL)
	cmd, in, out, stderr := child(t, w.config)
	if _, err := io.WriteString(in, hello+
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"show_list","arguments":{}}}`+"\n"+
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"plan_move","arguments":{"performer":"Ada"}}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	var said bytes.Buffer
	ended := make(chan struct{})
	go func() {
		select {
		case <-ended:
		case <-time.After(patient):
			t.Error("it outlives its input")
			_ = cmd.Process.Kill()
		}
	}()
	answers := 0
	for out.Scan() {
		said.Write(out.Bytes())
		var m struct {
			JSONRPC string `json:"jsonrpc"`
		}
		if json.Unmarshal(out.Bytes(), &m) != nil || m.JSONRPC != "2.0" {
			t.Fatalf("not protocol: %q", out.Text())
		}
		// The list's answer is out; the plan waits for the server.
		if answers++; answers == 2 {
			waitFor(t, "the plan's request", asked)
			_ = in.Close()
		}
	}
	if !strings.Contains(said.String(), `"total"`) || strings.Contains(said.String(), "Ada") {
		t.Errorf("names must be asked for: %s", said.String())
	}
	if err := cmd.Wait(); err != nil || answers < 2 || stderr.String() != "" {
		t.Errorf("%d answers, exit %v, stderr %q", answers, err, stderr)
	}
	close(ended)
	if got := w.tree("journal") + w.tree("reports"); got != "" {
		t.Errorf("it wrote %s", got)
	}
}

// yaml's errors quote what they cannot read.
func TestMCPBrokenConfig(t *testing.T) {
	w := newWorld(t)
	w.set("user: nas}", "user: nas, port: marker-key}")
	cmd, in, out, stderr := child(t, w.config)
	defer func() { _ = in.Close() }()
	for out.Scan() {
		t.Errorf("on stdout: %s", out.Text())
	}
	if err := cmd.Wait(); err == nil || strings.Contains(stderr.String(), "marker") || !strings.Contains(stderr.String(), "config check") {
		t.Errorf("%v: %s", err, stderr)
	}
}

func TestPlannedUnderHideNamesKeepsNoNames(t *testing.T) {
	lab := newMCPLab(t, func(_ *mcpLab, c *mcpConfig) { c.showNames = false })
	r := lab.m.planned("source", nil, &plan.Plan{Rows: []plan.Row{{SceneID: "1", Src: "/a/marker", Dst: "/b/marker", Oshash: "marker"}}})
	if s := fmt.Sprintf("%+v", r); strings.Contains(s, "marker") {
		t.Errorf("%s", s)
	}
}

// A host that answers while its disk does not: the job ends by itself.
func TestMCPQuarantineGivesUpOnADeadDisk(t *testing.T) {
	lab := newMCPLab(t, func(l *mcpLab, c *mcpConfig) { l.silent, c.quiet = true, 20*time.Millisecond })
	q := into[mcpJob](lab, toolQuarantine, nil).Quarantine
	for _, s := range q.Sides {
		if s.Error == nil || s.Error.Code != codeHost || !strings.Contains(s.Error.Message, "no answer in time") {
			t.Errorf("%+v", s)
		}
	}
}

// Calls that never come back do not pile up, and a job that needs one ends.
func TestMCPOneStuckCallAtATime(t *testing.T) {
	lab := newMCPLab(t, nil)
	release, entered := make(chan struct{}), make(chan struct{}, 9)
	stuck := func(context.Context) (int, error) { entered <- struct{}{}; <-release; return 1, nil }
	for range 3 {
		if _, err := alone(context.Background(), lab.m, "x", 20*time.Millisecond, stuck, nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
	}
	if len(entered) != 1 {
		t.Errorf("%d of them wait", len(entered))
	}
	close(release)
	if v, err := alone(context.Background(), lab.m, "x", patient, func(context.Context) (int, error) { return 2, nil }, nil); v != 2 || err != nil {
		t.Errorf("%d %v", v, err)
	}
}

// The stash-box's key is on a folder that does not answer.
func TestMCPPlanWithAStuckKeyFile(t *testing.T) {
	lab := newMCPLab(t, func(l *mcpLab, c *mcpConfig) {
		c.cfg.Layout.DuplicatesBox = "https://box.test/graphql"
		c.cfg.Identify.StashBoxes = []config.StashBox{{Endpoint: "https://box.test/graphql", APIKeyFile: filepath.Join(l.dir, "gone")}}
	})
	lab.code(codeConfig, toolPlan, margs{"performer": "Ada"})
	gate := make(chan struct{}, 1)
	gate <- struct{}{} // as a read that never came back leaves it
	lab.m.gates.Store("stash-box key", gate)
	lab.m.wait = 20 * time.Millisecond
	// The key gets as long as the call, so either may give up first.
	_, _ = lab.call(toolPlan, margs{"performer": "Ada"})
	if j := lab.until("failed", func(j mcpJob) bool { return j.State != "running" }); j.State != "failed" || j.Error.Code != codeConfig {
		t.Errorf("%+v", j)
	}
}

func TestMCPMarkerNamesNoComputer(t *testing.T) {
	lab := newMCPLab(t, nil)
	lab.write("curated/incoming/"+markerName, `{"host":"zorblat-nas","command":"run --performer Ada"}`)
	text, _ := lab.call(toolSetup, nil)
	if strings.Contains(text, "zorblat") || !strings.Contains(text, "a computer holds") {
		t.Errorf("%s", text)
	}
}

// One session and one refusal are enough: Cove locks accounts.
func TestMCPLogsInOnce(t *testing.T) {
	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	var dials atomic.Int32
	refuse := true
	lab := newMCPLab(t, func(l *mcpLab, c *mcpConfig) {
		c.cfg.Source.Server.Username, c.cfg.Source.Server.PasswordFile = "ada", password
		l.dialServer = func(name string) error {
			if name != "source" {
				return nil
			}
			dials.Add(1)
			if refuse {
				return fmt.Errorf("no: %w", cove.ErrUnauthorized)
			}
			return nil
		}
	})
	for range 5 {
		lab.code(codeLogin, toolPlan, margs{"performer": "Ada"})
	}
	if dials.Load() != 1 {
		t.Errorf("%d logins with a refused password", dials.Load())
	}
	// A corrected password is tried at once, and its session kept.
	refuse = false
	if err := os.WriteFile(password, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		into[mcpJob](lab, toolPlan, margs{"performer": "Ada"})
	}
	if dials.Load() != 2 {
		t.Errorf("%d logins", dials.Load())
	}
	// A session the server has ended is replaced.
	var broken atomic.Bool
	broken.Store(true)
	lab.before = func(context.Context) error {
		if broken.Swap(false) {
			return cove.ErrUnauthorized
		}
		return nil
	}
	lab.m.logins.was["source"] = login{with: lab.m.logins.was["source"].with, srv: lookedAt{lab.src, t, lab.before}}
	into[mcpJob](lab, toolPlan, margs{"performer": "Ada"})
	if dials.Load() != 3 {
		t.Errorf("%d logins after the session ended", dials.Load())
	}
}

// A name is cut to a length, maybe through a key in its title.
func TestMCPNoHalfKeyInAName(t *testing.T) {
	const key = "QzQz-zorblat-key-ZqZq"
	lab := newMCPLab(t, func(_ *mcpLab, c *mcpConfig) { c.cfg.Source.Server.APIKey = key })
	for pad := range 40 {
		lab.addSource(fmt.Sprintf("k/%d.mp4", pad), server.Scene{Title: strings.Repeat("x", 140+pad) + key, Date: "2020-01-01"}, lab.src.AddStudio("Of "+key, ""))
	}
	j := into[mcpJob](lab, toolPlan, margs{"performer": "Ada"})
	b, _ := json.Marshal(j)
	if j.Plan.Files != 43 || strings.Contains(string(b), "Qz") {
		t.Errorf("%d files: %s", j.Plan.Files, b)
	}
	for pad := range 60 {
		lab.addSource("loose/"+strings.Repeat("y", 130+pad)+key+".mp4", server.Scene{}, "")
	}
	for offset := 0; ; {
		j = into[mcpJob](lab, toolPlan, margs{"performer": "Ada"})
		if j.NextOffset > 0 {
			j = into[mcpJob](lab, toolStatus, margs{"offset": offset})
		}
		if b, _ = json.Marshal(j); strings.Contains(string(b), "Qz") {
			t.Fatalf("%s", b)
		}
		if offset = j.NextOffset; offset == 0 {
			break
		}
	}
	j = into[mcpJob](lab, toolPreview, margs{"performer": "Ada"})
	if b, _ = json.Marshal(j); j.Preview.Bring != 103 || strings.Contains(string(b), "Qz") {
		t.Errorf("%d files: %s", j.Preview.Bring, b)
	}
}

func TestMCPStartsNothingOnceClosed(t *testing.T) {
	lab := newMCPLab(t, nil)
	waitFor(t, "the end", lab.m.close())
	lab.code(codeInterrupted, toolPlan, margs{"performer": "Ada"})
}

// The SDK quotes a line it cannot read.
func TestMCPBadLineUnderHideNames(t *testing.T) {
	w := newWorld(t)
	cmd, in, out, stderr := child(t, w.config)
	_, _ = io.WriteString(in, `"Zorblat Woman"`+"\n")
	_ = in.Close()
	for out.Scan() {
		if strings.Contains(out.Text(), "Zorblat") {
			t.Errorf("%s", out.Text())
		}
	}
	_ = cmd.Wait()
	if strings.Contains(stderr.String(), "Zorblat") {
		t.Errorf("%s", stderr)
	}
}

// The end of a call frees whoever still waits on its connection.
func TestMCPConnectionEndsWithItsCall(t *testing.T) {
	lab := newMCPLab(t, func(l *mcpLab, _ *mcpConfig) { l.silent = true })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fs, err := lab.m.openHost(ctx, "source", lab.cfg.Source.SSH, patient)
	if err != nil {
		t.Fatal(err)
	}
	freed := make(chan struct{})
	go func() {
		_, _ = fs.ReadDir(context.Background(), "/")
		close(freed)
	}()
	cancel()
	waitFor(t, "the read", freed)
}
