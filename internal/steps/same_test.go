package steps

import (
	"bytes"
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

func hashOf(n string) string { return files.OshashBytes([]byte(video(n))) }

type sameRig struct {
	env      *Env
	src, dst string
	inputs   []plan.Input
	dstSrv   *memserver.Server
}

// newSameRig has a source scene "Title" (file s) and, on the destination
// under the name the source's would get, file d of the same stash-box id.
func newSameRig(t *testing.T, src, dst server.File) *sameRig {
	t.Helper()
	root := fstest.TempDir(t)
	r := &sameRig{src: path.Join(root, "src"), dst: path.Join(root, "dst"), dstSrv: memserver.New()}
	put(t, path.Join(r.src, "in", "s.mp4"), video("s"))
	put(t, path.Join(r.dst, "videos", "S", "2020", "2020-01-01 - Title.mp4"), video("d"))
	srcMap, _ := pathmap.New(map[string]string{"/media": r.src})
	dstMap, _ := pathmap.New(map[string]string{"/data": r.dst})
	src.Path, src.Size, src.Oshash = "/media/in/s.mp4", int64(len(video("s"))), hashOf("s")
	dst.Path, dst.Size, dst.Oshash = "/data/videos/S/2020/2020-01-01 - Title.mp4", int64(len(video("d"))), hashOf("d")
	// The two servers reach the box by different endpoints.
	r.inputs = []plan.Input{{Fallback: "F", Scene: server.Scene{
		ID: "7", Title: "Title", Date: "2020-01-01", Studio: &server.Studio{Name: "S"},
		StashIDs: []server.StashID{{Endpoint: "https://a.example.test", ID: "box-1"}}, Files: []server.File{src},
	}}}
	r.dstSrv.AddScene(server.Scene{Title: "Title", StashIDs: []server.StashID{{Endpoint: "https://b.example.test", ID: "box-1"}},
		Files: []server.File{dst}}, r.dstSrv.AddStudio("S", ""), nil, nil)
	l := config.Default().Layout
	l.DestRoot = path.Join(r.dst, "videos")
	rules, err := plan.RulesFrom(l)
	if err != nil {
		t.Fatal(err)
	}
	r.env = &Env{
		Rules: rules, Dst: r.dstSrv, SrcFS: shellFS{}, DstFS: local.FS{}, SrcPaths: srcMap, DstPaths: dstMap,
		Staging: path.Join(r.dst, "incoming"), Quarantine: path.Join(r.src, ".q"), Same: SameRules{Default: Ask},
	}
	return r
}

func (r *sameRig) selected(t *testing.T) *Selection {
	t.Helper()
	sel, err := Select(ctx, r.env, r.inputs)
	if err != nil {
		t.Fatal(err)
	}
	return sel
}

func TestSameSceneIsAskedAbout(t *testing.T) {
	r := newSameRig(t, server.File{Height: 1080, Duration: 600, Phash: "ff00ff00ff00ff00", Codec: "h264"},
		server.File{Height: 720, Duration: 601, Phash: "ff00ff00ff00ff03", Codec: "h264"})
	sel := r.selected(t)
	if len(sel.Items)+len(sel.Present) != 0 || len(sel.Same) != 1 {
		t.Fatalf("%+v", sel)
	}
	s := sel.Same[0]
	if s.Decision != Ask || s.PhashDistance != 2 || s.Better != "source" || s.Destination.Oshash != hashOf("d") || s.SceneID() != "7" {
		t.Fatalf("%+v", s)
	}
	if checks, err := CheckKept(ctx, r.env, sel.Same); err != nil || len(checks) != 0 {
		t.Fatalf("an undecided file was offered to the quarantine: %+v %v", checks, err)
	}
}

// unmatched takes the stash-box ids off the source's scene, the
// destination's, or both.
func (r *sameRig) unmatched(t *testing.T, src, dst bool) {
	t.Helper()
	if src {
		r.inputs[0].Scene.StashIDs = nil
	}
	if dst {
		if err := r.dstSrv.UpdateScene(ctx, r.dstSrv.Scenes()[0].ID, server.SceneUpdate{StashIDs: []server.StashID{}}); err != nil {
			t.Fatal(err)
		}
	}
}

// Without a shared stash-box id, a pair that looks alike and is equally long
// is listed; only the config settles it.
func TestSameSceneByLook(t *testing.T) {
	file := func(d float64, phash string) server.File {
		return server.File{Height: 1080, Duration: d, Phash: phash, Codec: "h264"}
	}
	src := file(600, "ff00ff00ff00ff00")
	twin := file(600.9, "ff00ff00ff00ff03")
	twin.Height = 720
	best, both := SameRules{Default: KeepBest}, SameRules{Default: KeepBoth}
	for name, tc := range map[string]struct {
		dst              server.File
		srcBare, dstBare bool
		rules            SameRules
		want             string
	}{
		"neither matched":         {twin, true, true, best, "| 7:ask!"},
		"only the source matched": {twin, false, true, best, "| 7:ask!"},
		"only the destination":    {twin, true, false, best, "| 7:ask!"},
		"ask":                     {twin, true, true, SameRules{Default: Ask}, "| 7:ask!"},
		"keep both":               {twin, true, true, both, "7 |"},
		"keep_source":             {twin, true, true, SameRules{Default: Ask, KeepSource: []string{hashOf("s")}}, "7 |"},
		"keep_destination": {twin, true, true, SameRules{Default: Ask, KeepDestination: map[string]string{hashOf("s"): hashOf("d")}},
			"| 7:keep_destination"},
		"longer":           {file(602, "ff00ff00ff00ff00"), true, true, best, "7 |"},
		"looks different":  {file(600, "ff00ff00ff00ff07"), true, true, best, "7 |"},
		"no phash":         {file(600, ""), true, true, best, "7 |"},
		"unknown duration": {file(0, "ff00ff00ff00ff00"), true, true, best, "7 |"},
	} {
		r := newSameRig(t, src, tc.dst)
		r.unmatched(t, tc.srcBare, tc.dstBare)
		r.env.Same, r.env.DstQuarantine = tc.rules, path.Join(r.dst, ".q")
		sel := r.selected(t)
		if got := verdict(sel); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
		if len(sel.Same) == 1 && !sel.Same[0].LooksOnly {
			t.Errorf("%s: %+v", name, sel.Same[0])
		}
		if name == "keep_source" && (sel.Items[0].Replaces == nil || sel.Items[0].Replaces.DestinationScene == "") {
			t.Errorf("%s: nothing is replaced: %+v", name, sel.Items[0])
		}
	}

	// Matched to two different scenes: the ids say they are not one.
	r := newSameRig(t, src, twin)
	r.inputs[0].Scene.StashIDs = []server.StashID{{Endpoint: "https://a.example.test", ID: "box-2"}}
	r.env.Same = best
	if got := verdict(r.selected(t)); got != "7 |" {
		t.Errorf("two ids: %q", got)
	}
}

func TestSameIDOtherCut(t *testing.T) {
	for name, dst := range map[string]server.File{
		"duration": {Duration: 900},
		"phash":    {Duration: 600, Phash: "00ff00ff00ff00ff"},
	} {
		r := newSameRig(t, server.File{Duration: 600, Phash: "ff00ff00ff00ff00"}, dst)
		if sel := r.selected(t); len(sel.Same) != 0 || len(sel.Items) != 1 {
			t.Errorf("%s: %+v", name, sel)
		}
	}
	// A file only the server remembers is no second encode.
	r := newSameRig(t, server.File{Duration: 600}, server.File{Duration: 600})
	if err := os.Remove(path.Join(r.dst, "videos", "S", "2020", "2020-01-01 - Title.mp4")); err != nil {
		t.Fatal(err)
	}
	if sel := r.selected(t); len(sel.Same) != 0 || len(sel.Items) != 1 || sel.Items[0].Conflict != "" {
		t.Errorf("gone from disk: %+v", sel)
	}
}

func TestSameSceneKeepBoth(t *testing.T) {
	r := newSameRig(t, server.File{}, server.File{})
	for name, rules := range map[string]SameRules{
		"by default": {Default: KeepBoth},
		"by oshash":  {Default: Ask, KeepBoth: []string{hashOf("s")}},
	} {
		r.env.Same = rules
		sel := r.selected(t)
		// Its plain name is taken by the other encode, which must not skip it.
		if len(sel.Same) != 0 || len(sel.Items) != 1 || sel.Items[0].Conflict != "" || path.Base(sel.Items[0].Dst) != "2020-01-01 - Title (2).mp4" {
			t.Errorf("%s: %+v", name, sel)
		}
	}
}

func TestSameSceneKeepDestination(t *testing.T) {
	r := newSameRig(t, server.File{}, server.File{})
	src := path.Join(r.src, "in", "s.mp4")
	kept := path.Join(r.dst, "videos", "S", "2020", "2020-01-01 - Title.mp4")

	// Naming a file that is not there quarantines and copies nothing.
	r.env.Same.KeepDestination = map[string]string{hashOf("s"): "0123456789abcdef"}
	sel := r.selected(t)
	if len(sel.Items) != 0 || len(sel.Same) != 1 || sel.Same[0].Problem == "" {
		t.Fatalf("%+v", sel)
	}
	if checks, err := CheckKept(ctx, r.env, sel.Same); err != nil || len(checks) != 1 || checks[0].Verified() {
		t.Fatalf("%+v %v", checks, err)
	}

	r.env.Same.KeepDestination = map[string]string{hashOf("s"): hashOf("d")}
	sel = r.selected(t)
	checks, err := CheckKept(ctx, r.env, sel.Same)
	if err != nil || len(checks) != 1 || !checks[0].Verified() || checks[0].Dst != kept || checks[0].Instead != hashOf("d") {
		t.Fatalf("%+v %v", checks, err)
	}
	if r.env.Journal, err = journal.Open(fstest.TempDir(t), "test"); err != nil {
		t.Fatal(err)
	}
	day := "2020-02-02"
	if q, err := Quarantine(ctx, r.env, r.env.Quarantine, day, checks); err != nil || q.Files != 1 || present(src) {
		t.Fatalf("%+v %v", q, err)
	}
	_ = r.env.Journal.Finish()

	verdict := func(want string) {
		t.Helper()
		doomed, err := PlanPurge(ctx, r.env, QuarantineDay(r.env.Quarantine, day), nil)
		if err != nil || len(doomed) == 0 {
			t.Fatalf("%+v %v", doomed, err)
		}
		if (want == "") != (doomed[0].Problem == "") || !strings.Contains(doomed[0].Problem, want) {
			t.Fatalf("purge says %q, want %q", doomed[0].Problem, want)
		}
	}
	verdict("")
	// The kept file replaced by something else, then gone: the quarantined
	// one may be the only good copy left.
	put(t, kept, video("x"))
	verdict("has changed")
	if err := os.Remove(kept); err != nil {
		t.Fatal(err)
	}
	verdict("not on disk")
	// The record beside the file carries the decision, not the config;
	// without it nothing speaks for deleting the file.
	put(t, kept, video("d"))
	r.env.Same.KeepDestination = nil
	verdict("")
	if err := os.Remove(QuarantinePath(r.env.Quarantine, day, src) + recordSuffix); err != nil {
		t.Fatal(err)
	}
	verdict("no longer has a file with this oshash")
}

func TestBetter(t *testing.T) {
	for _, tc := range []struct {
		src, dst Encode
		want     string
	}{
		{Encode{Height: 1080, BitRate: 1}, Encode{Height: 720, BitRate: 9}, "source"},
		{Encode{Height: 720, Codec: "h264", BitRate: 5e6}, Encode{Height: 720, Codec: "h264", BitRate: 8e6}, "destination"},
		{Encode{Height: 720, Codec: "h264", BitRate: 5e6}, Encode{Height: 720, Codec: "hevc", BitRate: 3e6}, ""},
		{Encode{Height: 720, Codec: "h264", BitRate: 5000}, Encode{Height: 720, Codec: "h264", BitRate: 5010}, ""},
	} {
		if got, _ := better(tc.src, tc.dst); got != tc.want {
			t.Errorf("%+v / %+v: %q, want %q", tc.src, tc.dst, got, tc.want)
		}
	}
	if d := phashDistance("ff", ""); d != -1 {
		t.Errorf("unknown phash: %d", d)
	}
}

const sameHash = "ff00ff00ff00ff00"

func TestKeepBestDecides(t *testing.T) {
	big, small := server.File{Height: 1080, Duration: 600, Phash: sameHash, Codec: "h264"}, server.File{Height: 720, Duration: 600, Phash: sameHash, Codec: "h264"}
	noPhash, hevc := big, big
	noPhash.Phash = ""
	hevc.Codec = "hevc"
	for name, tc := range map[string]struct {
		src, dst server.File
		q        string
		want     Decision
		problem  string
	}{
		"source better":      {big, small, "/q", KeepSource, ""},
		"no quarantine":      {big, small, "", Ask, "destination_dir"},
		"destination better": {small, big, "", KeepDestination, ""},
		"no phash":           {noPhash, small, "/q", Ask, "phash"},
		"other codec":        {hevc, big, "/q", Ask, ""},
	} {
		r := newSameRig(t, tc.src, tc.dst)
		r.env.Same.Default, r.env.DstQuarantine = KeepBest, tc.q
		sel := r.selected(t)
		var s SameScene
		switch {
		case len(sel.Items) == 1 && sel.Items[0].Replaces != nil:
			s = *sel.Items[0].Replaces
			if sel.Items[0].Conflict != "" || path.Base(sel.Items[0].Dst) != "2020-01-01 - Title (2).mp4" {
				t.Errorf("%s: the old name must wait for the server to forget it: %+v", name, sel.Items[0])
			}
		case len(sel.Same) == 1:
			s = sel.Same[0]
		default:
			t.Fatalf("%s: %+v", name, sel)
		}
		if s.Decision != tc.want || (tc.problem == "") != (s.Problem == "") || !strings.Contains(s.Problem, tc.problem) {
			t.Errorf("%s: %s %q", name, s.Decision, s.Problem)
		}
	}
}

func TestOneFileReplacesAnother(t *testing.T) {
	same := map[string]*SameScene{}
	for src, h := range map[string]int{"/a": 1080, "/b": 2160, "/c": 1440} {
		same[src] = &SameScene{Decision: KeepSource, Source: Encode{Path: src, Height: h}, Destination: Encode{Path: "/d", Height: 720}}
	}
	oneEach(same)
	if same["/b"].Decision != KeepSource || same["/a"].Decision != Ask || same["/c"].Decision != Ask {
		t.Fatalf("%+v %+v %+v", same["/a"], same["/b"], same["/c"])
	}
}

// streamFS also copies, as an SSH host with rsync would.
type streamFS struct {
	shellFS
	rsync fakeRsync
}

func (s *streamFS) Stream(ctx context.Context, in io.Reader, line func(string), argv ...string) error {
	return s.rsync.Stream(ctx, in, line, argv...)
}

func TestReplace(t *testing.T) { testReplace(t, "box-1") }

// TestReplaceByLook is a replacement between files with no stash-box id.
func TestReplaceByLook(t *testing.T) { testReplace(t, "") }

func testReplace(t *testing.T, id string) {
	better := server.File{Height: 1080, Duration: 600, Phash: sameHash}
	worse := server.File{Height: 720, Duration: 600, Phash: sameHash, ID: "old"}
	r := newSameRig(t, better, worse)
	if id == "" {
		r.unmatched(t, true, true)
		r.env.Same.KeepSource = []string{hashOf("s")}
	}
	old := path.Join(r.dst, "videos", "S", "2020", "2020-01-01 - Title.mp4")
	// Another name than the planned one, with subtitles that must follow.
	was := path.Join(r.dst, "videos", "S", "2020", "Old name.mp4")
	if err := os.Rename(old, was); err != nil {
		t.Fatal(err)
	}
	put(t, strings.TrimSuffix(was, ".mp4")+".en.srt", "subs")
	oldScene := r.dstSrv.Scenes()[0].ID
	r.dstSrv.MoveFile(oldScene, 0, "/data/videos/S/2020/Old name.mp4")
	r.env.Same.Default, r.env.DstQuarantine = KeepBest, path.Join(r.dst, ".q")
	r.env.SrcFS, r.env.DstFS = &streamFS{}, &streamFS{}
	r.env.Streams = 1
	jdir := fstest.TempDir(t)
	var err error
	if r.env.Journal, err = journal.Open(jdir, "test"); err != nil {
		t.Fatal(err)
	}
	copied := func() []*Item {
		t.Helper()
		sel := r.selected(t)
		ready, err := Copy(ctx, r.env, sel)
		if err != nil || len(ready) != 1 {
			t.Fatalf("%v %v", ready, err)
		}
		return ready
	}

	// A copy that came out wrong replaces nothing.
	ready := copied()
	bad := []byte(video("s"))
	bad[len(bad)/2] ^= 1
	put(t, ready[0].Staged, string(bad))
	if placed, err := Place(ctx, r.env, ready); err == nil || len(placed) != 0 || !present(was) || present(ready[0].Staged) {
		t.Fatalf("a damaged copy: %v %v", placed, err)
	}

	placed, err := Place(ctx, r.env, copied())
	if err != nil || len(placed) != 1 || !present(old) || present(was) || !present(strings.TrimSuffix(old, ".mp4")+".en.srt") {
		t.Fatalf("%v %v", placed, err)
	}
	day := r.env.today
	aside := QuarantinePath(r.env.DstQuarantine, day, was)
	if !present(aside) || !present(aside+recordSuffix) {
		t.Fatal("the old file is not in the destination's quarantine")
	}

	checkAdopted(t, r, placed, oldScene)
	checkReplacedPurge(t, r, jdir, day, old, was)
}

// checkAdopted: the new file joins the curated scene, and the old one's
// record goes once the journal has.
func checkAdopted(t *testing.T, r *sameRig, placed []*Item, oldScene string) {
	t.Helper()
	newScene := r.dstSrv.AddScene(server.Scene{Files: []server.File{{ID: "new", Path: "/data/videos/S/2020/2020-01-01 - Title.mp4", Size: int64(len(video("s"))), Oshash: hashOf("s")}}}, "", nil, nil)
	stand, ids, err := Adopt(ctx, r.env, placed)
	if err != nil || len(stand) != 1 || len(ids) != 1 || ids[0] != oldScene {
		t.Fatalf("%v %v %v", stand, ids, err)
	}
	if _, still := r.dstSrv.Scene(newScene); still {
		t.Error("the new scene was not merged")
	}
	sc, _ := r.dstSrv.Scene(oldScene)
	if sc.Title != "Title" || len(sc.Files) != 2 || sc.Files[0].ID != "new" || sc.Files[0].Phash != sameHash {
		t.Fatalf("the curated scene: %+v", sc)
	}
	if left := r.env.WithoutReplaced([]server.Scene{sc}); len(left) != 1 || len(left[0].Files) != 1 {
		t.Fatalf("the replaced file would still be planned: %+v", left)
	}
	if err := r.env.Journal.Finish(); err != nil {
		t.Fatal(err)
	}
	if err := Forget(ctx, r.env, placed); err != nil {
		t.Fatal(err)
	}
	if sc, _ = r.dstSrv.Scene(oldScene); len(sc.Files) != 1 {
		t.Fatalf("the old record stayed: %+v", sc.Files)
	}
}

// checkReplacedPurge: purge deletes the old file only while the new one is
// there, and restore puts it back.
func checkReplacedPurge(t *testing.T, r *sameRig, jdir, day, old, was string) {
	t.Helper()
	view, err := r.env.DestinationQuarantine()
	if err != nil {
		t.Fatal(err)
	}
	dayDir := QuarantineDay(r.env.DstQuarantine, day)
	doomed, err := PlanPurge(ctx, view, dayDir, nil)
	if err != nil || len(doomed) != 2 || doomed[0].Problem != "" {
		t.Fatalf("%+v %v", doomed, err)
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	if doomed, err = PlanPurge(ctx, view, dayDir, nil); err != nil || doomed[0].Problem == "" || doomed[1].Problem == "" {
		t.Fatalf("without the new file: %+v %v", doomed, err)
	}
	rs, err := PlanRestore(ctx, view.SrcFS, dayDir, dayDir)
	if err != nil || len(rs) != 1 || rs[0].To != was {
		t.Fatalf("%+v %v", rs, err)
	}
	if view.Journal, err = journal.Open(jdir, "restore"); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, view, dayDir, rs); err != nil || !present(was) || present(dayDir) {
		t.Fatalf("restore: %v", err)
	}
	// The scan gives the restored file a scene of its own.
	scene := r.dstSrv.Scenes()[0].ID
	r.dstSrv.AddScene(server.Scene{Files: []server.File{{ID: "back", Path: r.env.DstPaths.ToServer(was), Oshash: hashOf("d")}}}, "", nil, nil)
	if err := Reattach(ctx, view, rs); err != nil {
		t.Fatal(err)
	}
	if sc, _ := r.dstSrv.Scene(scene); len(r.dstSrv.Scenes()) != 1 || sc.Title != "Title" || sc.Files[0].ID != "back" {
		t.Fatalf("the restored file is not on its curated scene: %+v", sc)
	}
	_ = view.Journal.Finish()
}

func TestReplaceIsUndone(t *testing.T) {
	r := newSameRig(t, server.File{Height: 1080, Duration: 600, Phash: sameHash}, server.File{Height: 720, Duration: 600, Phash: sameHash})
	r.env.Same.Default, r.env.DstQuarantine = KeepBest, path.Join(r.dst, ".q")
	r.env.SrcFS, r.env.DstFS = &streamFS{}, &streamFS{}
	r.env.Streams = 1
	var err error
	if r.env.Journal, err = journal.Open(fstest.TempDir(t), "test"); err != nil {
		t.Fatal(err)
	}
	ready, err := Copy(ctx, r.env, r.selected(t))
	if err != nil {
		t.Fatal(err)
	}
	if placed, err := Place(ctx, r.env, ready); err != nil || len(placed) != 1 {
		t.Fatalf("%v %v", placed, err)
	}
	r.env.Journal.Abandon()
	if _, err := journal.Undo(ctx, r.env.Journal.Path(), map[string]files.FS{"destination": local.FS{}}, false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path.Join(r.dst, "videos", "S", "2020", "2020-01-01 - Title.mp4"))
	if err != nil || string(got) != video("d") || present(r.env.DstQuarantine) {
		t.Fatalf("the old file is not back as it was: %v", err)
	}
}

// replacing is a rig whose better source file has been placed over "was",
// with its journal still open.
func replacing(t *testing.T, was string) (r *sameRig, placed []*Item) {
	t.Helper()
	r = newSameRig(t, server.File{Height: 1080, Duration: 600, Phash: sameHash}, server.File{Height: 720, Duration: 600, Phash: sameHash, ID: "old"})
	dir := path.Join(r.dst, "videos", "S", "2020")
	if err := os.Rename(path.Join(dir, "2020-01-01 - Title.mp4"), path.Join(dir, was)); err != nil {
		t.Fatal(err)
	}
	put(t, path.Join(dir, strings.TrimSuffix(was, path.Ext(was))+".en.srt"), "subs")
	r.dstSrv.MoveFile(r.dstSrv.Scenes()[0].ID, 0, "/data/videos/S/2020/"+was)
	r.env.Same.Default, r.env.DstQuarantine = KeepBest, path.Join(r.dst, ".q")
	r.env.SrcFS, r.env.DstFS, r.env.Streams = &streamFS{}, &streamFS{}, 1
	var err error
	if r.env.Journal, err = journal.Open(fstest.TempDir(t), "test"); err != nil {
		t.Fatal(err)
	}
	ready, err := Copy(ctx, r.env, r.selected(t))
	if err != nil {
		t.Fatal(err)
	}
	if placed, err = Place(ctx, r.env, ready); err != nil || len(placed) != 1 {
		t.Fatalf("%v %v", placed, err)
	}
	return r, placed
}

func tree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			out = append(out, strings.TrimPrefix(filepath.ToSlash(p), dir+"/"))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "|")
}

// The new file keeps the old one's stem, so the subtitle does not move:
// undo must not take it for a leftover link.
func TestUndoKeepsSubtitleOfTheSameName(t *testing.T) {
	r, _ := replacing(t, "2020-01-01 - Title.mkv")
	r.env.Journal.Abandon()
	if _, err := journal.Undo(ctx, r.env.Journal.Path(), map[string]files.FS{"destination": local.FS{}}, false); err != nil {
		t.Fatal(err)
	}
	if got := tree(t, path.Join(r.dst, "videos")); got != "S/2020/2020-01-01 - Title.en.srt|S/2020/2020-01-01 - Title.mkv" {
		t.Fatal(got)
	}
}

func TestUnadoptedReplacementIsTakenBack(t *testing.T) {
	newFile := server.File{ID: "new", Path: "/data/videos/S/2020/2020-01-01 - Title.mp4", Size: int64(len(video("s"))), Oshash: hashOf("s")}
	for name, scanned := range map[string]func(*memserver.Server){
		"not picked up": func(*memserver.Server) {},
		"on a scene with metadata": func(srv *memserver.Server) {
			srv.AddScene(server.Scene{Title: "Someone's work", Files: []server.File{newFile}}, "", nil, nil)
		},
		"on a scene with other files": func(srv *memserver.Server) {
			srv.AddScene(server.Scene{Files: []server.File{newFile, {ID: "x", Path: "/data/videos/x.mp4", Oshash: "x"}}}, "", nil, nil)
		},
	} {
		r, placed := replacing(t, "Old name.mp4")
		scanned(r.dstSrv)
		before := len(r.dstSrv.Scenes())
		stand, scenes, err := Adopt(ctx, r.env, placed)
		if err == nil || len(stand)+len(scenes) != 0 || len(r.dstSrv.Scenes()) != before {
			t.Errorf("%s: %v %v %v", name, stand, scenes, err)
		}
		if errors.Is(err, ErrUndoNeeded) {
			t.Errorf("%s: %v", name, err)
		}
		if got := tree(t, r.dst); got != "incoming"+r.src+"/in/s.mp4|videos/S/2020/Old name.en.srt|videos/S/2020/Old name.mp4" {
			t.Errorf("%s: the destination has %s", name, got)
		}
		_ = r.env.Journal.Finish()
	}
}

// blindFS cannot stat one path, as after a lost connection.
type blindFS struct {
	*streamFS
	path string
}

func (b blindFS) Stat(ctx context.Context, p string) (files.Info, error) {
	if p == b.path {
		return files.Info{}, errors.New("connection lost")
	}
	return b.streamFS.Stat(ctx, p)
}

func TestForgetOnlyTheReplacedFile(t *testing.T) {
	r, placed := replacing(t, "Old name.mp4")
	id := r.dstSrv.Scenes()[0].ID
	r.dstSrv.AddScene(server.Scene{Files: []server.File{{ID: "new", Path: "/data/videos/S/2020/2020-01-01 - Title.mp4", Oshash: hashOf("s")}}}, "", nil, nil)
	if _, _, err := Adopt(ctx, r.env, placed); err != nil {
		t.Fatal(err)
	}
	// Another file of the scene, on a disk that is not there just now.
	r.dstSrv.AddScene(server.Scene{Files: []server.File{{ID: "away", Path: "/elsewhere/v.mp4", Oshash: "away"}}}, "", nil, nil)
	for _, sc := range r.dstSrv.Scenes() {
		if sc.ID != id {
			if err := r.dstSrv.AbsorbScene(ctx, id, sc.ID, "new"); err != nil {
				t.Fatal(err)
			}
		}
	}
	old := path.Join(r.dst, "videos", "S", "2020", "Old name.mp4")
	fs := r.env.DstFS.(*streamFS)
	r.env.DstFS = blindFS{fs, old}
	if err := Forget(ctx, r.env, placed); err == nil || len(r.env.replaced) != 1 {
		t.Fatalf("a file that cannot be seen was taken for one that is there: %v", err)
	}
	r.env.DstFS = fs
	if err := Forget(ctx, r.env, placed); err != nil || len(r.env.replaced) != 0 {
		t.Fatal(err)
	}
	sc, _ := r.dstSrv.Scene(id)
	if len(sc.Files) != 2 || sc.Files[1].ID != "away" {
		t.Fatalf("%+v", sc.Files)
	}
	_ = r.env.Journal.Finish()
}

// A later process knows nothing of the replacement: the server's records
// and the disk must be enough to keep the old name free.
func TestReplanLeavesAStaleNameFree(t *testing.T) {
	r, placed := replacing(t, "2020-01-01 - Title.mp4")
	r.dstSrv.AddScene(server.Scene{Files: []server.File{{ID: "new", Path: "/data/videos/S/2020/2020-01-01 - Title (2).mp4", Oshash: hashOf("s"), Size: 1}}}, "", nil, nil)
	if _, _, err := Adopt(ctx, r.env, placed); err != nil {
		t.Fatal(err)
	}
	sc := r.dstSrv.Scenes()[0]
	sc.Date = "2020-01-01"
	r.env.replaced = nil
	moved, err := Replan(ctx, r.env, []plan.Input{{Scene: sc, Fallback: "F"}})
	if err != nil || len(moved) != 0 {
		t.Fatalf("%v %v", moved, err)
	}
	if err := Forget(ctx, r.env, placed); err != nil {
		t.Fatal(err)
	}
	sc = r.dstSrv.Scenes()[0]
	sc.Date = "2020-01-01"
	r.env.replaced = nil
	if moved, err = Replan(ctx, r.env, []plan.Input{{Scene: sc, Fallback: "F"}}); err != nil || len(moved) != 1 || path.Base(moved[0].Dst) != "2020-01-01 - Title.mp4" {
		t.Fatalf("%v %v", moved, err)
	}
	_ = r.env.Journal.Finish()
}

func TestStagingIsNoCopy(t *testing.T) {
	r := newSameRig(t, server.File{Duration: 600}, server.File{Duration: 900})
	staged := path.Join(r.env.Staging, r.src, "in", "s.mp4")
	put(t, staged, video("s"))
	r.dstSrv.AddScene(server.Scene{Title: "Tagged", Files: []server.File{{Path: "/data/incoming" + r.src + "/in/s.mp4", Size: int64(len(video("s"))), Oshash: hashOf("s")}}}, "", nil, nil)
	sel := r.selected(t)
	if len(sel.Present) != 0 || len(sel.Items) != 1 || !sel.Items[0].InStaging {
		t.Fatalf("a staged copy the server scanned passed for the library's: %+v", sel)
	}
	checks, err := Verify(ctx, r.env, []plan.Row{sel.Items[0].Row}, r.inputs, false)
	if err != nil || checks[0].Verified() {
		t.Fatalf("%+v %v", checks, err)
	}
}

// A source file the destination server still lists at a path its disk no
// longer has, its scene's better encode being there: the file is compared
// with that one, and the log says so instead of bringing it over again.
func TestListedButGoneMeetsTheOtherEncode(t *testing.T) {
	r := newSameRig(t, server.File{Height: 720, Duration: 600, Phash: "ff00ff00ff00ff00", Codec: "h264"},
		server.File{Height: 1080, Duration: 601, Phash: "ff00ff00ff00ff03", Codec: "h264"})
	r.env.Same.Default = KeepBest
	r.dstSrv.AddScene(server.Scene{StashIDs: []server.StashID{{Endpoint: "https://b.example.test", ID: "box-1"}},
		Files: []server.File{{Path: "/data/videos/S/2020/old.mp4", Size: int64(len(video("s"))), Oshash: hashOf("s")}}}, "", nil, nil)
	var log bytes.Buffer
	r.env.Log = &log
	sel := r.selected(t)
	if len(sel.Items) != 0 || len(sel.Same) != 1 || sel.Same[0].Decision != KeepDestination {
		t.Fatalf("%+v", sel)
	}
	if !strings.Contains(log.String(), "compared with the scene's encode that is there") || strings.Contains(log.String(), "bringing") {
		t.Errorf("log:\n%s", log.String())
	}
}
