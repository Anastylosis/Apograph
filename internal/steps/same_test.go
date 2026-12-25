package steps

import (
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
		if err != nil || len(doomed) != 1 {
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
	// Without the decision nothing speaks for deleting it.
	put(t, kept, video("d"))
	r.env.Same.KeepDestination = nil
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
