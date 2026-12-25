package steps

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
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
	root := t.TempDir()
	r := &sameRig{src: filepath.Join(root, "src"), dst: filepath.Join(root, "dst"), dstSrv: memserver.New()}
	put(t, filepath.Join(r.src, "in", "s.mp4"), video("s"))
	put(t, filepath.Join(r.dst, "videos", "S", "2020", "2020-01-01 - Title.mp4"), video("d"))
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
	l.DestRoot = filepath.Join(r.dst, "videos")
	rules, err := plan.RulesFrom(l)
	if err != nil {
		t.Fatal(err)
	}
	r.env = &Env{
		Rules: rules, Dst: r.dstSrv, SrcFS: shellFS{}, DstFS: local.FS{}, SrcPaths: srcMap, DstPaths: dstMap,
		Staging: filepath.Join(r.dst, "incoming"), Quarantine: filepath.Join(r.src, ".q"), Same: SameRules{Default: Ask},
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
	if err := os.Remove(filepath.Join(r.dst, "videos", "S", "2020", "2020-01-01 - Title.mp4")); err != nil {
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
		if len(sel.Same) != 0 || len(sel.Items) != 1 || sel.Items[0].Conflict != "" || filepath.Base(sel.Items[0].Dst) != "2020-01-01 - Title (2).mp4" {
			t.Errorf("%s: %+v", name, sel)
		}
	}
}

func TestSameSceneKeepDestination(t *testing.T) {
	r := newSameRig(t, server.File{}, server.File{})
	src := filepath.Join(r.src, "in", "s.mp4")
	kept := filepath.Join(r.dst, "videos", "S", "2020", "2020-01-01 - Title.mp4")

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
	if r.env.Journal, err = journal.Open(t.TempDir(), "test"); err != nil {
		t.Fatal(err)
	}
	day := "2020-02-02"
	if q, err := Quarantine(ctx, r.env, r.env.Quarantine, day, checks); err != nil || q.Files != 1 || present(src) {
		t.Fatalf("%+v %v", q, err)
	}
	_ = r.env.Journal.Finish()

	verdict := func(want string) {
		t.Helper()
		doomed, err := PlanPurge(ctx, r.env, QuarantineDay(r.env.Quarantine, day))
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
			if sel.Items[0].Conflict != "" || filepath.Base(sel.Items[0].Dst) != "2020-01-01 - Title (2).mp4" {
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

func TestReplace(t *testing.T) {
	better := server.File{Height: 1080, Duration: 600, Phash: sameHash}
	worse := server.File{Height: 720, Duration: 600, Phash: sameHash, ID: "old"}
	r := newSameRig(t, better, worse)
	old := filepath.Join(r.dst, "videos", "S", "2020", "2020-01-01 - Title.mp4")
	// Another name than the planned one, with subtitles that must follow.
	was := filepath.Join(r.dst, "videos", "S", "2020", "Old name.mp4")
	if err := os.Rename(old, was); err != nil {
		t.Fatal(err)
	}
	put(t, strings.TrimSuffix(was, ".mp4")+".en.srt", "subs")
	oldScene := r.dstSrv.Scenes()[0].ID
	r.dstSrv.MoveFile(oldScene, 0, "/data/videos/S/2020/Old name.mp4")
	r.env.Same.Default, r.env.DstQuarantine = KeepBest, filepath.Join(r.dst, ".q")
	r.env.SrcFS, r.env.DstFS = &streamFS{}, &streamFS{}
	r.env.Streams = 1
	jdir := t.TempDir()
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
	ids, err := Adopt(ctx, r.env, placed)
	if err != nil || len(ids) != 1 || ids[0] != oldScene {
		t.Fatalf("%v %v", ids, err)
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
	doomed, err := PlanPurge(ctx, view, dayDir)
	if err != nil || len(doomed) != 2 || doomed[0].Problem != "" {
		t.Fatalf("%+v %v", doomed, err)
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	if doomed, err = PlanPurge(ctx, view, dayDir); err != nil || doomed[0].Problem == "" || doomed[1].Problem == "" {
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
	_ = view.Journal.Finish()
}

func TestReplaceIsUndone(t *testing.T) {
	r := newSameRig(t, server.File{Height: 1080, Duration: 600, Phash: sameHash}, server.File{Height: 720, Duration: 600, Phash: sameHash})
	r.env.Same.Default, r.env.DstQuarantine = KeepBest, filepath.Join(r.dst, ".q")
	r.env.SrcFS, r.env.DstFS = &streamFS{}, &streamFS{}
	r.env.Streams = 1
	var err error
	if r.env.Journal, err = journal.Open(t.TempDir(), "test"); err != nil {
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
	got, err := os.ReadFile(filepath.Join(r.dst, "videos", "S", "2020", "2020-01-01 - Title.mp4"))
	if err != nil || string(got) != video("d") || present(r.env.DstQuarantine) {
		t.Fatalf("the old file is not back as it was: %v", err)
	}
}
