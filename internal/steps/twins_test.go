package steps

import (
	"os"
	"path"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
)

// newcomers is a rig whose source has these files of one scene, named a, b,
// c..., and whose destination has none of it.
func newcomers(t *testing.T, fs ...server.File) *sameRig {
	t.Helper()
	r := newSameRig(t, server.File{}, server.File{})
	if err := os.Remove(path.Join(r.dst, "videos", "S", "2020", "2020-01-01 - Title.mp4")); err != nil {
		t.Fatal(err)
	}
	scene := r.inputs[0].Scene
	r.inputs = nil
	for i, f := range fs {
		n := string(rune('a' + i))
		put(t, path.Join(r.src, "in", n+".mp4"), video(n))
		f.Path, f.Size, f.Oshash = "/media/in/"+n+".mp4", int64(len(video(n))), hashOf(n)
		sc := scene
		sc.ID, sc.Files = n, []server.File{f}
		r.inputs = append(r.inputs, plan.Input{Scene: sc, Fallback: "F"})
	}
	return r
}

// verdict is what comes over and what is left, as "b | a:keep_destination".
func verdict(sel *Selection) string {
	var out []string
	for _, it := range sel.Items {
		out = append(out, it.SceneID)
	}
	out = append(out, "|")
	for _, s := range sel.Same {
		d := string(s.Decision)
		if s.Problem != "" {
			d += "!"
		}
		out = append(out, s.SceneID()+":"+d)
	}
	return strings.Join(out, " ")
}

func TestNewEncodesAreCompared(t *testing.T) {
	enc := func(height int, change ...func(*server.File)) server.File {
		f := server.File{Height: height, Duration: 600, Phash: sameHash, Codec: "h264"}
		for _, c := range change {
			c(&f)
		}
		return f
	}
	hevc := func(f *server.File) { f.Codec = "hevc" }
	noPhash := func(f *server.File) { f.Phash = "" }
	longer := func(f *server.File) { f.Duration = 900 }
	other := func(f *server.File) { f.Phash = "00ff00ff00ff00ff" }
	hd, uhd := enc(1080), enc(2160)
	keep := func(d Decision) SameRules { return SameRules{Default: d} }
	for name, tc := range map[string]struct {
		files []server.File
		rules SameRules
		want  string
	}{
		"the best comes":        {[]server.File{hd, uhd, enc(720)}, keep(KeepBest), "b | a:keep_destination c:keep_destination"},
		"one file, two names":   {[]server.File{hd, hd}, keep(KeepBest), "a | b:keep_destination"},
		"cannot tell":           {[]server.File{hd, enc(1080, hevc)}, keep(KeepBest), "a | b:ask"},
		"no phash":              {[]server.File{enc(1080, noPhash), uhd}, keep(KeepBest), "b | a:ask!"},
		"ask":                   {[]server.File{hd, uhd}, keep(Ask), "b | a:ask"},
		"keep both":             {[]server.File{hd, uhd}, keep(KeepBoth), "a b |"},
		"other duration":        {[]server.File{hd, enc(2160, longer)}, keep(KeepBest), "a b |"},
		"other phash":           {[]server.File{hd, enc(2160, other)}, keep(KeepBest), "a b |"},
		"keep_both":             {[]server.File{hd, uhd}, SameRules{Default: KeepBest, KeepBoth: []string{hashOf("a")}}, "a b |"},
		"keep_source":           {[]server.File{hd, uhd}, SameRules{Default: KeepBest, KeepSource: []string{hashOf("a")}}, "a | b:ask!"},
		"keep_destination":      {[]server.File{hd, uhd}, SameRules{Default: Ask, KeepDestination: map[string]string{hashOf("b"): hashOf("a")}}, "a | b:keep_destination"},
		"keep_destination typo": {[]server.File{hd, uhd}, SameRules{Default: KeepBest, KeepDestination: map[string]string{hashOf("b"): "0123456789abcdef"}}, "a | b:keep_destination!"},
		// a waits for a decision of its own, so b is not given up for it.
		"nobody to lead": {[]server.File{hd, uhd}, SameRules{Default: KeepBest, KeepDestination: map[string]string{
			hashOf("a"): "0123456789abcdef", hashOf("b"): "0123456789abcdef"}}, "| a:keep_destination! b:keep_destination!"},
	} {
		r := newcomers(t, tc.files...)
		r.env.Same = tc.rules
		sel := r.selected(t)
		got := verdict(sel)
		if got == "b a |" { // the plan's order is by name
			got = "a b |"
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
		for _, s := range sel.Same {
			if s.New != (len(sel.Items) == 1) || len(sel.Items) == 1 && s.Destination.Path != sel.Items[0].Dst {
				t.Errorf("%s: %+v", name, s)
			}
		}
	}

	// With no stash-box id the better one still comes, and the other is asked
	// about: looks alone put nothing in quarantine.
	bare := newcomers(t, hd, uhd)
	for i := range bare.inputs {
		bare.inputs[i].Scene.StashIDs = nil
	}
	bare.env.Same = keep(KeepBest)
	if sel := bare.selected(t); verdict(sel) != "b | a:ask!" || !sel.Same[0].LooksOnly {
		t.Errorf("by look: %s %+v", verdict(sel), sel.Same)
	}

	// The better one's name is taken by a stranger: the other must not go.
	r := newcomers(t, hd, uhd)
	r.env.Same = keep(KeepBest)
	sel := r.selected(t)
	put(t, sel.Items[0].Dst, "a stranger")
	sel = r.selected(t)
	if got := verdict(sel); got != "b | a:ask!" || !strings.Contains(sel.Same[0].Problem, "cannot come over") {
		t.Errorf("name taken: %s %+v", got, sel.Same)
	}
}

func TestNewEncodeLeftBehindIsChecked(t *testing.T) {
	enc := func(h int) server.File {
		return server.File{Height: h, Duration: 600, Phash: sameHash, Codec: "h264"}
	}
	r := newcomers(t, enc(720), enc(1080))
	r.env.Same.Default = KeepBest
	sel := r.selected(t)
	dry, err := CheckKept(ctx, r.env, sel.Same)
	if err != nil || len(dry) != 1 || !dry[0].Verified() || dry[0].Dst != sel.Items[0].Dst {
		t.Fatalf("dry run: %+v %v", dry, err)
	}
	if r.env.Journal, err = journal.Open(fstest.TempDir(t), "test"); err != nil {
		t.Fatal(err)
	}
	// Committed, but the better one did not make it: nothing may go.
	if checks, err := CheckKept(ctx, r.env, sel.Same); err != nil || checks[0].Verified() {
		t.Fatalf("%+v %v", checks, err)
	}
	put(t, sel.Items[0].Dst, video("b"))
	r.dstSrv.AddScene(server.Scene{Files: []server.File{{Path: r.env.DstPaths.ToServer(sel.Items[0].Dst), Size: int64(len(video("b"))), Oshash: hashOf("b")}}}, "", nil, nil)
	if checks, err := CheckKept(ctx, r.env, sel.Same); err != nil || !checks[0].Verified() || checks[0].Instead != hashOf("b") {
		t.Fatalf("%+v %v", checks, err)
	}
	_ = r.env.Journal.Finish()
}

func TestOneFileInTwoContainers(t *testing.T) {
	base := server.File{Height: 1080, Duration: 1201.6, Phash: "ff00ff00ff00ff00", Codec: "h264"}
	for name, tc := range map[string]struct {
		change func(*server.File)
		def    Decision
		want   Decision
	}{
		"same":          {func(f *server.File) { f.Phash = "ff00ff00ff00ff03" }, KeepBest, KeepDestination},
		"asked":         {func(*server.File) {}, Ask, Ask},
		"looks further": {func(f *server.File) { f.Phash = "ff00ff00ff00ff07" }, KeepBest, Ask},
		"no phash":      {func(f *server.File) { f.Phash = "" }, KeepBest, Ask},
		"longer":        {func(f *server.File) { f.Duration += 2 }, KeepBest, Ask},
		"other codec":   {func(f *server.File) { f.Codec = "hevc" }, KeepBest, Ask},
	} {
		src := base
		tc.change(&src)
		r := newSameRig(t, src, base)
		r.env.Same.Default = tc.def
		sel := r.selected(t)
		if len(sel.Same) != 1 || sel.Same[0].Decision != tc.want {
			t.Errorf("%s: %+v", name, sel)
		}
	}
	s := SameScene{Source: Encode{Height: 1080, Codec: "h264", BitRate: 1030, Duration: 5}, Destination: Encode{Height: 1080, Codec: "h264", BitRate: 1000, Duration: 5}}
	if s.oneFile() {
		t.Error("3% apart in bitrate passed for one file")
	}
}

func TestRenamedBehindTheServer(t *testing.T) {
	r := newSameRig(t, server.File{}, server.File{})
	dir := path.Join(r.dst, "videos", "S", "2020")
	listed, now := path.Join(dir, "Before.mp4"), path.Join(dir, "After.mp4")
	r.dstSrv.AddScene(server.Scene{Files: []server.File{{Path: r.env.DstPaths.ToServer(listed), Size: int64(len(video("s"))), Oshash: hashOf("s")}}}, "", nil, nil)
	// Another file of the same size is not it.
	put(t, path.Join(dir, "Other.mp4"), video("o"))
	if sel := r.selected(t); len(sel.Renamed) != 0 || len(sel.Items)+len(sel.Same) != 1 {
		t.Fatalf("a file that is gone: %+v", sel)
	}
	put(t, now, video("s"))
	sel := r.selected(t)
	if len(sel.Items)+len(sel.Same)+len(sel.Present) != 0 || len(sel.Renamed) != 1 {
		t.Fatalf("%+v", sel)
	}
	if got := sel.Renamed[0]; got.Listed != listed || got.OnDisk != now || got.Folder() != dir || got.Source != path.Join(r.src, "in", "s.mp4") {
		t.Fatalf("%+v", got)
	}
}
