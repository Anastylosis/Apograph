package steps

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/local"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/memserver"
)

var ctx = context.Background()

// fakeRsync is the source host: rsync copies locally, as the real one
// would push to the destination.
type fakeRsync struct {
	local.FS
	calls int
}

func (f *fakeRsync) Run(context.Context, ...string) ([]byte, error) { return nil, errors.New("unused") }

func (f *fakeRsync) Stream(_ context.Context, stdin io.Reader, line func(string), argv ...string) error {
	f.calls++
	root, dest := argv[len(argv)-2], argv[len(argv)-1]
	_, staging, _ := strings.Cut(dest, ":")
	list, _ := io.ReadAll(bufio.NewReader(stdin))
	for _, rel := range strings.Split(strings.TrimSuffix(string(list), "\x00"), "\x00") {
		data, err := os.ReadFile(path.Join(root, rel))
		if err != nil {
			return err
		}
		to := path.Join(staging, rel)
		if err := os.MkdirAll(path.Dir(to), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(to, data, 0o644); err != nil {
			return err
		}
		line(strings.TrimPrefix(rel, "./"))
	}
	return nil
}

// fakeServer knows a fixed set of scenes; a scan learns the oshash of
// every file under the scanned folders.
type fakeServer struct {
	*memserver.Server
	scenes  []server.Scene
	have    map[string]bool
	paths   map[string]string
	host    *pathmap.Map
	scanned []string
}

func (f *fakeServer) Kind() string                              { return "fake" }
func (f *fakeServer) Info(context.Context) (server.Info, error) { return server.Info{}, nil }
func (f *fakeServer) Lacks() map[server.Capability]string       { return nil }
func (f *fakeServer) AnyFile(context.Context) (server.File, bool, error) {
	return server.File{}, false, nil
}
func (f *fakeServer) ScenesByPerformer(context.Context, string) ([]server.Scene, error) {
	return f.scenes, nil
}
func (f *fakeServer) ScenesByStudio(context.Context, string) ([]server.Scene, error) {
	return f.scenes, nil
}

func (f *fakeServer) OshashPaths(_ context.Context, hashes []string) (map[string][]string, error) {
	out := map[string][]string{}
	for _, h := range hashes {
		if f.have[h] {
			out[h] = nil
			if p, ok := f.paths[h]; ok {
				out[h] = []string{p}
			}
		}
	}
	return out, nil
}

// ScenesByOshash knows the files a scan found.
func (f *fakeServer) ScenesByOshash(_ context.Context, hashes []string) (map[string]server.Scene, error) {
	out := map[string]server.Scene{}
	for _, h := range hashes {
		if p, ok := f.paths[h]; ok {
			out[h] = server.Scene{ID: "d" + h, Files: []server.File{{Path: p, Oshash: h}}}
		}
	}
	return out, nil
}

func (f *fakeServer) ScanVideos(ctx context.Context, _, folders []string) error {
	return f.Scan(ctx, folders)
}

func (f *fakeServer) Scan(_ context.Context, paths []string) error {
	f.scanned = append(f.scanned, paths...)
	for _, p := range paths {
		err := filepath.Walk(f.host.ToHost(p), func(fp string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || filepath.Ext(fp) == ".srt" {
				return err
			}
			h, err := files.Oshash(ctx, local.FS{}, fp)
			f.have[h] = true
			if f.paths == nil {
				f.paths = map[string]string{}
			}
			f.paths[h] = f.host.ToServer(filepath.ToSlash(fp))
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func put(t *testing.T, p, data string) {
	t.Helper()
	if err := os.MkdirAll(path.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func video(name string) string { return strings.Repeat(name, 4096) }

func present(p string) bool {
	return fstest.Present(p)
}

func TestRun(t *testing.T) {
	src, dst, jdir := fstest.TempDir(t), fstest.TempDir(t), fstest.TempDir(t)
	put(t, path.Join(src, "in", "a.mp4"), video("a"))
	put(t, path.Join(src, "in", "b.mp4"), video("b"))
	put(t, path.Join(src, "in", "c.mp4"), video("c"))
	put(t, path.Join(src, "in", "d.mp4"), video("d"))
	put(t, path.Join(src, "in", "a.en.srt"), "subtitle")
	// Already taken on the destination, and already staged by an earlier run.
	put(t, path.Join(dst, "videos", "S", "2020", "2020-01-01 - C.mp4"), video("o"))
	put(t, path.Join(dst, "incoming", strings.TrimPrefix(src, "/"), "in", "d.mp4"), video("d"))

	srcMap, _ := pathmap.New(map[string]string{"/media": src})
	dstMap, _ := pathmap.New(map[string]string{"/media": dst})
	st := &server.Studio{Name: "S"}
	scene := func(id, title, file string) server.Scene {
		data := video(file[:1])
		return server.Scene{ID: id, Title: title, Date: "2020-01-01", Studio: st, Files: []server.File{
			{Path: "/media/in/" + file, Size: int64(len(data)), Oshash: files.OshashBytes([]byte(data))},
		}}
	}
	srcSrv := &fakeServer{Server: memserver.New(), scenes: []server.Scene{scene("1", "A", "a.mp4"), scene("2", "B", "b.mp4"), scene("3", "C", "c.mp4"), scene("4", "D", "d.mp4")}}
	// Cove gives small files no oshash: the step computes it.
	srcSrv.scenes[0].Files[0].Oshash = ""
	dstSrv := &fakeServer{Server: memserver.New(), have: map[string]bool{files.OshashBytes([]byte(video("b"))): true}, host: dstMap}

	l := config.Default().Layout
	l.DestRoot = path.Join(dst, "videos")
	rules, err := plan.RulesFrom(l)
	if err != nil {
		t.Fatal(err)
	}
	rsync := &fakeRsync{}
	env := &Env{
		Rules: rules, Src: srcSrv, Dst: dstSrv, SrcFS: rsync, DstFS: local.FS{},
		SrcPaths: srcMap, DstPaths: dstMap, Staging: path.Join(dst, "incoming"), Streams: 2,
		Target: Target{User: "u", Host: "dest", Port: 22}, Sidecars: true,
	}
	var inputs []plan.Input
	for _, sc := range srcSrv.scenes {
		inputs = append(inputs, plan.Input{Scene: sc, Fallback: "F"})
	}

	sel, err := Select(ctx, env, inputs)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Item{}
	for _, it := range sel.Items {
		byName[path.Base(it.Src)] = it
	}
	if len(sel.Present) != 1 || len(sel.Items) != 3 || byName["c.mp4"].Conflict == "" || !byName["d.mp4"].InStaging {
		t.Fatalf("selection: %+v", sel)
	}
	if sel.Bytes() != int64(len(video("a"))) {
		t.Fatalf("bytes %d", sel.Bytes())
	}

	if env.Journal, err = journal.Open(jdir, "test"); err != nil {
		t.Fatal(err)
	}
	ready, err := Copy(ctx, env, sel)
	if err != nil || len(ready) != 2 || rsync.calls != 1 {
		t.Fatalf("copy: %d ready, %d calls, %v", len(ready), rsync.calls, err)
	}
	placed, err := Place(ctx, env, ready)
	if err != nil || len(placed) != 2 {
		t.Fatalf("place: %v", err)
	}
	for _, f := range []string{"2020-01-01 - A.mp4", "2020-01-01 - A.en.srt", "2020-01-01 - D.mp4"} {
		if !present(path.Join(dst, "videos", "S", "2020", f)) {
			t.Errorf("%s not placed", f)
		}
	}
	if present(path.Join(dst, "incoming", strings.TrimPrefix(src, "/"), "in")) {
		t.Error("emptied staging folder left behind")
	}
	missing, err := Scan(ctx, env, placed)
	if err != nil || len(missing) != 0 || len(dstSrv.scanned) != 1 || dstSrv.scanned[0] != "/media/videos/S/2020" {
		t.Fatalf("scan: %v %v %v", dstSrv.scanned, missing, err)
	}

	checkUndoKeepsStaging(t, env, inputs, src, dst)
}

// checkUndoKeepsStaging undoes the run: placed files go back to staging,
// where the next run finds them whole and places them without copying.
func checkUndoKeepsStaging(t *testing.T, env *Env, inputs []plan.Input, src, dst string) {
	t.Helper()
	env.Journal.Abandon()
	if _, err := journal.Undo(ctx, env.Journal.Path(), map[string]files.FS{"destination": local.FS{}}, false); err != nil {
		t.Fatal(err)
	}
	staged := path.Join(dst, "incoming", strings.TrimPrefix(src, "/"), "in")
	if present(path.Join(dst, "videos", "S", "2020", "2020-01-01 - A.mp4")) || !present(path.Join(staged, "a.mp4")) ||
		present(path.Join(dst, "videos", "S", "2020", "2020-01-01 - A.en.srt")) || !present(path.Join(staged, "a.en.srt")) {
		t.Error("undo did not put a.mp4 and its subtitles back in staging")
	}
	if !present(path.Join(src, "in", "a.mp4")) || !present(path.Join(dst, "videos", "S", "2020", "2020-01-01 - C.mp4")) {
		t.Error("undo touched what the run did not make")
	}
	again, err := Select(ctx, env, inputs)
	if err != nil {
		t.Fatal(err)
	}
	// The destination server still lists a.mp4, but the file is gone.
	inStaging := 0
	for _, it := range again.Items {
		if it.Conflict == "" && !it.InStaging {
			t.Errorf("%s would be copied again", it.Src)
		}
		if it.InStaging {
			inStaging++
		}
	}
	if inStaging != 2 || len(again.Present) != 1 {
		t.Errorf("after undo: %d in staging, %d present", inStaging, len(again.Present))
	}
}

func TestStreamsOf(t *testing.T) {
	items := []*Item{{Row: plan.Row{Size: 10}}, {Row: plan.Row{Size: 7}}, {Row: plan.Row{Size: 5}}, {Row: plan.Row{Size: 4}}}
	s := streamsOf(items, 2)
	if len(s) != 2 {
		t.Fatal(len(s))
	}
	sum := func(xs []*Item) (n int64) {
		for _, x := range xs {
			n += x.Size
		}
		return
	}
	if sum(s[0]) != 14 || sum(s[1]) != 12 {
		t.Fatalf("%d %d", sum(s[0]), sum(s[1]))
	}
	if len(streamsOf(items[:1], 4)) != 1 {
		t.Fatal("empty streams kept")
	}
}

func TestReplan(t *testing.T) {
	dst, jdir := fstest.TempDir(t), fstest.TempDir(t)
	lib := path.Join(dst, "videos")
	old := path.Join(lib, "Old Name", "2020", "2020-01-01 - Old.mp4")
	put(t, old, video("x"))
	put(t, path.Join(lib, "Old Name", "2020", "2020-01-01 - Old.srt"), "subtitle")
	put(t, path.Join(lib, "Keep", "2020", "2020-01-01 - Keep.mp4"), video("k"))
	dstMap, _ := pathmap.New(map[string]string{"/media": dst})

	srv := memserver.New()
	st := srv.AddStudio("New Studio", "")
	keep := srv.AddStudio("Keep", "")
	inputs := []plan.Input{}
	for _, sc := range []struct {
		title, path, studio string
	}{{"Better Title", "/media/videos/Old Name/2020/2020-01-01 - Old.mp4", st}, {"Keep", "/media/videos/Keep/2020/2020-01-01 - Keep.mp4", keep}} {
		id := srv.AddScene(server.Scene{Title: sc.title, Date: "2020-01-01", Files: []server.File{{Path: sc.path, Oshash: sc.title}}}, sc.studio, nil, nil)
		full, _ := srv.Scene(id)
		inputs = append(inputs, plan.Input{Scene: full, Fallback: "F"})
	}
	l := config.Default().Layout
	l.DestRoot = lib
	rules, _ := plan.RulesFrom(l)
	j, err := journal.Open(jdir, "test")
	if err != nil {
		t.Fatal(err)
	}
	env := &Env{Rules: rules, Dst: srv, DstFS: local.FS{}, DstPaths: dstMap, Journal: j}
	moved, err := Replan(ctx, env, inputs)
	if err != nil || len(moved) != 1 {
		t.Fatalf("%v %v", moved, err)
	}
	if !present(path.Join(lib, "New Studio", "2020", "2020-01-01 - Better Title.mp4")) || present(path.Join(lib, "Old Name")) ||
		!present(path.Join(lib, "New Studio", "2020", "2020-01-01 - Better Title.srt")) {
		t.Fatal("not moved, or the emptied folder kept")
	}
	// The second scan is for the subtitle: Stash can miss it in the first.
	if len(srv.Scanned) != 2 || strings.Join(srv.Scanned[0], "|") != "/media/videos|/media/videos/New Studio/2020" ||
		strings.Join(srv.Scanned[1], "|") != "/media/videos/New Studio/2020" {
		t.Fatalf("scanned %v", srv.Scanned)
	}

	// Without subtitles one scan is enough.
	plain := path.Join(lib, "Plain", "2020", "2020-01-01 - Plain.mp4")
	put(t, plain, video("p"))
	id := srv.AddScene(server.Scene{Title: "Renamed", Date: "2020-01-01", Files: []server.File{{Path: "/media/videos/Plain/2020/2020-01-01 - Plain.mp4", Oshash: "p"}}}, st, nil, nil)
	full, _ := srv.Scene(id)
	srv.Scanned = nil
	if moved, err := Replan(ctx, env, []plan.Input{{Scene: full, Fallback: "F"}}); err != nil || len(moved) != 1 || len(srv.Scanned) != 1 {
		t.Fatalf("%v %v, scanned %v", moved, err, srv.Scanned)
	}
	_ = j.Finish()
}

// A studio spelled in another case on the server keeps the folder already
// on disk: no move, no second folder.
func TestReplanKeepsFolderSpelling(t *testing.T) {
	dst, jdir := fstest.TempDir(t), fstest.TempDir(t)
	lib := path.Join(dst, "videos")
	have := path.Join(lib, "Example Studio", "2020", "2020-01-01 - Title.mp4")
	put(t, have, video("x"))
	dstMap, _ := pathmap.New(map[string]string{"/media": dst})
	srv := memserver.New()
	st := srv.AddStudio("example studio", "")
	id := srv.AddScene(server.Scene{Title: "Title", Date: "2020-01-01", Files: []server.File{{Path: "/media/videos/Example Studio/2020/2020-01-01 - Title.mp4", Oshash: "x"}}}, st, nil, nil)
	full, _ := srv.Scene(id)
	l := config.Default().Layout
	l.DestRoot = lib
	rules, _ := plan.RulesFrom(l)
	j, err := journal.Open(jdir, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Finish() }()
	env := &Env{Rules: rules, Dst: srv, DstFS: local.FS{}, DstPaths: dstMap, Journal: j}
	moved, err := Replan(ctx, env, []plan.Input{{Scene: full, Fallback: "F"}})
	if err != nil || len(moved) != 0 || !present(have) {
		t.Fatalf("moved %v %v", moved, err)
	}
}

func TestExclude(t *testing.T) {
	src, dst := fstest.TempDir(t), fstest.TempDir(t)
	srcMap, _ := pathmap.New(map[string]string{"/media": src})
	dstMap, _ := pathmap.New(map[string]string{"/media": dst})
	st := &server.Studio{Name: "S"}
	hash := func(n string) string { return files.OshashBytes([]byte(video(n))) }
	var inputs []plan.Input
	for i, n := range []string{"a", "b", "c", "d", "e"} {
		put(t, path.Join(src, n+".mp4"), video(n))
		f := server.File{Path: "/media/" + n + ".mp4", Size: int64(len(video(n))), Oshash: hash(n)}
		if n == "c" {
			f.Oshash = "" // Cove gives small files none.
		}
		// All one title: whatever stays in the plan competes for its name.
		inputs = append(inputs, plan.Input{Scene: server.Scene{ID: string(rune('1' + i)), Title: "T", Studio: st, Files: []server.File{f}}})
	}
	l := config.Default().Layout
	l.DestRoot = path.Join(dst, "videos")
	rules, _ := plan.RulesFrom(l)
	env := &Env{
		Rules: rules, Dst: &fakeServer{have: map[string]bool{hash("d"): true}}, SrcFS: &fakeRsync{}, DstFS: local.FS{},
		SrcPaths: srcMap, DstPaths: dstMap, Staging: path.Join(dst, "incoming"),
		Exclude: []string{path.Join(src, "a.mp4"), "/media/b.mp4", hash("c"), hash("d"), "0123456789abcdef"},
	}
	sel, err := Select(ctx, env, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(sel.Items) != 1 || path.Base(sel.Items[0].Src) != "e.mp4" || len(sel.Present) != 0 || len(sel.Excluded) != 4 {
		t.Fatalf("%+v", sel)
	}
	if strings.Join(sel.Unmatched, " ") != "0123456789abcdef" {
		t.Fatalf("unmatched %v", sel.Unmatched)
	}
}
