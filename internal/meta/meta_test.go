package meta

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/memserver"
)

var ctx = context.Background()

const (
	srcBox = "http://box.internal.test/graphql"
	dstBox = "https://box.rig.test/graphql"
)

func id(s string) server.StashID { return server.StashID{Endpoint: srcBox, ID: s} }

type fixture struct {
	src, dst *memserver.Server
	arrivals []Arrival
	dstIDs   map[string]string // oshash -> destination scene id
}

// file h on the source scene, and an unnamed copy on the destination.
func (f *fixture) add(t *testing.T, h, path string, src server.Scene, studioID string, performers, tags []string) {
	t.Helper()
	src.Files = []server.File{{Path: "/data/" + h + ".mp4", Oshash: h, Phash: "ph-" + h}}
	sid := f.src.AddScene(src, studioID, performers, tags)
	full, _ := f.src.Scene(sid)
	f.arrivals = append(f.arrivals, Arrival{Oshash: h, Source: full})
	f.dstIDs[h] = f.dst.AddScene(server.Scene{Files: []server.File{{Path: path, Oshash: h}}}, "", nil, nil)
}

func newFixture() *fixture {
	f := &fixture{src: memserver.New(), dst: memserver.New(), dstIDs: map[string]string{}}
	f.src.Boxes = []server.Box{{Name: "Box", Endpoint: srcBox}}
	f.dst.Boxes = []server.Box{{Name: "Box", Endpoint: dstBox}}
	return f
}

func TestImport(t *testing.T) {
	f := newFixture()
	network := f.src.AddStudio("Example Network", "")
	studio := f.src.AddStudio("Example Studio", network, id("st-1"))
	woman := f.src.AddPerformer("Example Woman", "FEMALE", id("pf-1"))
	man := f.src.AddPerformer("Example Man", "MALE")
	tag := f.src.AddTag("Example Tag")
	f.src.Covers = map[string][]byte{}

	// a: the source has an id the box will not match: copied.
	f.add(t, "a", "/media/videos/S/a.mp4", server.Scene{Title: "A", Date: "2020-01-02", Code: "C1", URLs: []string{"https://a.test"},
		StashIDs: []server.StashID{id("sc-a")}}, studio, []string{woman, man}, []string{tag})
	// b: Identify finds a different scene than the source names: disagree.
	f.add(t, "b", "/media/videos/S/b.mp4", server.Scene{Title: "B source", StashIDs: []server.StashID{id("sc-b")}}, studio, nil, nil)
	// c: only the destination identifies it, and the source's curated title wins.
	f.add(t, "c", "/media/videos/S/c.mp4", server.Scene{Title: "C curated", Date: "2021-01-01", URLs: []string{"https://c.test"}}, studio, nil, nil)
	// d: no ids anywhere, blank on the destination: filled.
	f.add(t, "d", "/media/videos/S/d.mp4", server.Scene{Title: "D"}, studio, []string{woman}, nil)
	// e: an unnamed file the source has an id for gets who is in it, no claim.
	f.add(t, "e", "/media/videos/F/_unidentified/e.mp4", server.Scene{Title: "E", StashIDs: []server.StashID{id("sc-e")}}, studio, []string{woman}, []string{tag})
	// f: an unnamed file without an id gets what the source knows.
	f.add(t, "f", "/media/videos/F/_unidentified/f.mp4", server.Scene{Details: "F details"}, "", []string{woman, man}, nil)
	// g: the source knows nothing either.
	f.add(t, "g", "/media/videos/F/_unidentified/g.mp4", server.Scene{}, "", nil, nil)

	f.dst.OnIdentify = func(s *memserver.Server, sceneIDs []string, o server.IdentifyOptions) error {
		if !slices.Equal(o.Sources, []string{dstBox}) || !slices.Contains(o.ExcludeGenders, "MALE") {
			t.Errorf("identify options %+v", o)
		}
		title := "B from the box"
		if err := s.UpdateScene(ctx, f.dstIDs["b"], server.SceneUpdate{Title: &title, StashIDs: []server.StashID{{Endpoint: dstBox, ID: "sc-other"}}}); err != nil {
			return err
		}
		ctitle := "C curated - 1080p"
		return s.UpdateScene(ctx, f.dstIDs["c"], server.SceneUpdate{Title: &ctitle, Date: ptr("2021-01-05"),
			URLs: []string{"https://box.test/c"}, StashIDs: []server.StashID{{Endpoint: dstBox, ID: "sc-c"}}})
	}

	env := &Env{Src: f.src, Dst: f.dst, ExcludeGenders: []string{"MALE"}, UnidentifiedDir: "_unidentified"}
	res, err := Import(ctx, env, f.arrivals)
	if err != nil {
		t.Fatal(err)
	}
	ids := func(ms []Match) (out []string) {
		for _, m := range ms {
			for h, sid := range f.dstIDs {
				if sid == m.SceneID {
					out = append(out, h)
				}
			}
		}
		slices.Sort(out)
		return
	}
	if res.Phashes != 7 || res.Identified != 7 {
		t.Errorf("phashes %d identified %d", res.Phashes, res.Identified)
	}
	for name, got := range map[string][]string{"copied": ids(res.Copied), "disagree": ids(res.Disagree), "new": ids(res.New), "filled": ids(res.Filled)} {
		want := map[string]string{"copied": "a", "disagree": "b", "new": "c", "filled": "d,e,f"}[name]
		if strings.Join(got, ",") != want {
			t.Errorf("%s: %v, want %s", name, got, want)
		}
	}

	checkCopied(t, f)
	if b, _ := f.dst.Scene(f.dstIDs["b"]); b.Title != "B from the box" {
		t.Errorf("disagreeing scene curated: %q", b.Title)
	}
	c, _ := f.dst.Scene(f.dstIDs["c"])
	if c.Title != "C curated" || c.Date != "2021-01-01" || len(c.URLs) != 2 {
		t.Errorf("curated: %+v", c)
	}
	checkUnnamed(t, f)
	if res.Curated["title"] != 1 || res.Curated["date"] != 1 || res.Curated["urls"] != 1 {
		t.Errorf("curated counts %v", res.Curated)
	}
	if len(res.Scenes) != 7 {
		t.Errorf("%d scenes", len(res.Scenes))
	}
}

func checkUnnamed(t *testing.T, f *fixture) {
	t.Helper()
	e, _ := f.dst.Scene(f.dstIDs["e"])
	if e.Title != "" || e.Studio != nil || len(e.StashIDs) != 0 || len(e.Performers) != 1 || len(e.Tags) != 1 {
		t.Errorf("unnamed, with an id on the source: %+v", e)
	}
	g, _ := f.dst.Scene(f.dstIDs["f"])
	if g.Details != "F details" || len(g.Performers) != 1 || g.Performers[0].Name != "Example Woman" {
		t.Errorf("unnamed, without an id: %+v", g)
	}
}

func checkCopied(t *testing.T, f *fixture) {
	t.Helper()
	a, _ := f.dst.Scene(f.dstIDs["a"])
	if a.Title != "A" || a.Code != "C1" || a.Studio == nil || a.Studio.Name != "Example Studio" ||
		a.Studio.Parent == nil || a.Studio.Parent.Name != "Example Network" || len(a.Tags) != 1 ||
		len(a.Performers) != 1 || a.Performers[0].Name != "Example Woman" || a.Files[0].Phash != "ph-a" {
		t.Errorf("copied: %+v", a)
	}
	if len(a.StashIDs) != 1 || a.StashIDs[0].Endpoint != dstBox || a.Performers[0].StashIDs[0].Endpoint != dstBox {
		t.Errorf("endpoints not mapped by box name: %+v", a)
	}
}

func ptr(s string) *string { return &s }

func TestIdentifySkipped(t *testing.T) {
	f := newFixture()
	f.dst.Boxes = nil
	f.add(t, "a", "/media/videos/S/a.mp4", server.Scene{Title: "A"}, "", nil, nil)
	res, err := Import(ctx, &Env{Src: f.src, Dst: f.dst, UnidentifiedDir: "_unidentified"}, f.arrivals)
	if err != nil || res.IdentifySkipped == "" || len(f.dst.Identified) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestStripFormat(t *testing.T) {
	for in, want := range map[string]string{
		"Title - 1080p":  "title",
		"Title [4K] mp4": "title",
		"Title (HD)":     "title",
		"HD Title":       "hd title",
	} {
		if got := stripFormat(in); got != want {
			t.Errorf("stripFormat(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOneFailureLeavesTheOthers(t *testing.T) {
	f := newFixture()
	studio := f.src.AddStudio("Example Studio", "")
	for _, h := range []string{"a", "b", "c"} {
		f.add(t, h, "/media/videos/S/"+h+".mp4", server.Scene{Title: strings.ToUpper(h)}, studio, nil, nil)
	}
	png := []byte("\x89PNG\r\n\x1a\n0000")
	f.src.Covers = map[string][]byte{
		f.arrivals[0].Source.ID: []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`),
		f.arrivals[2].Source.ID: png,
	}
	f.dst.Covers = map[string][]byte{}
	broken := true
	f.dst.OnUpdate = func(_ *memserver.Server, sid string, u server.SceneUpdate) error {
		switch {
		case u.Cover != nil && broken:
			return errors.New("not this cover")
		case sid == f.dstIDs["b"] && broken:
			return errors.New("refused")
		}
		return nil
	}
	env := &Env{Src: f.src, Dst: f.dst, NoIdentify: true}
	res, err := Import(ctx, env, f.arrivals)
	if err == nil || !strings.Contains(err.Error(), "b.mp4: refused") || strings.Contains(err.Error(), "cover") {
		t.Errorf("error %v", err)
	}
	if res == nil || len(res.Filled) != 2 || len(res.Unfinished) != 1 || res.Unfinished[0].Oshash != "b" {
		t.Fatalf("result %+v", res)
	}
	if len(f.dst.Covers) != 0 {
		t.Errorf("covers %v", f.dst.Covers)
	}

	file := PendingFile{Path: filepath.Join(t.TempDir(), "j", PendingName), From: "http://s", To: "http://d"}
	other := PendingFile{Path: file.Path, From: "http://x", To: "http://d"}
	if err := errors.Join(other.Write(f.arrivals[:1]), file.Write(f.arrivals), file.Write(res.Unfinished)); err != nil {
		t.Fatal(err)
	}
	waiting, err := file.Read()
	if err != nil || len(waiting) != 1 || waiting[0].Oshash != "b" {
		t.Fatalf("waiting %+v %v", waiting, err)
	}
	gone := Pending{Oshash: "z", SceneID: "999"}
	moved := Pending{Oshash: "y", SceneID: f.arrivals[0].Source.ID}
	again, err := env.Arrivals(ctx, append(waiting, gone, moved), f.arrivals[2:])
	if err != nil || len(again) != 2 || again[1].Oshash != "b" {
		t.Fatalf("arrivals %+v %v", again, err)
	}
	broken = false
	if res, err = Import(ctx, env, again); err != nil || len(res.Unfinished) != 0 {
		t.Fatalf("again: %+v %v", res, err)
	}
	if sc, _ := f.dst.Scene(f.dstIDs["b"]); sc.Title != "B" {
		t.Errorf("b is %+v", sc)
	}
	if err := file.Write(nil); err != nil {
		t.Fatal(err)
	}
	if rest, err := other.Read(); err != nil || len(rest) != 1 {
		t.Errorf("another server's went with it: %v %v", rest, err)
	}
	if err := other.Write(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file.Path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an empty list is kept: %v", err)
	}
}

// Every video failing is the server's trouble: it is not asked on and on.
func TestManyFailuresStop(t *testing.T) {
	f := newFixture()
	studio := f.src.AddStudio("Example Studio", "")
	for i := range 20 {
		h := string(rune('a' + i))
		f.add(t, h, "/media/videos/S/"+h+".mp4", server.Scene{Title: h}, studio, nil, nil)
	}
	n := 0
	f.dst.OnUpdate = func(*memserver.Server, string, server.SceneUpdate) error { n++; return errors.New("down") }
	res, err := Import(ctx, &Env{Src: f.src, Dst: f.dst, NoIdentify: true}, f.arrivals)
	if err == nil || n != tooMany || len(res.Unfinished) != 20 {
		t.Errorf("%d tries, %d unfinished, %v", n, len(res.Unfinished), err)
	}
}

func TestNewPerformersAndStudiosGetAPicture(t *testing.T) {
	f := newFixture()
	png := []byte("\x89PNG\r\n\x1a\n0000")
	top := f.src.AddStudio("Example Network", "")
	studio := f.src.AddStudio("Example Studio", top)
	linked := f.src.AddPerformer("Example Linked", "FEMALE", id("pf-1"))
	plain := f.src.AddPerformer("Example Plain", "FEMALE")
	drawn := f.src.AddPerformer("Example Drawn", "FEMALE")
	dressed := f.src.AddPerformer("Example Dressed", "FEMALE")
	for _, k := range []string{"studio " + studio, "performer " + linked, "performer " + plain, "performer " + dressed} {
		f.src.Pictures[k] = png
	}
	f.src.Pictures["performer "+drawn] = []byte("<svg></svg>")
	own := f.dst.AddPerformer("Example Dressed", "FEMALE")
	f.dst.Pictures["performer "+own] = []byte("her own")
	for _, h := range []string{"a", "b"} {
		f.add(t, h, "/media/videos/S/"+h+".mp4", server.Scene{Title: h}, studio, []string{linked, plain, drawn, dressed}, nil)
	}
	var filled []string
	f.dst.OnFill = func(s *memserver.Server, pid string, e server.StashID) error {
		filled = append(filled, e.Endpoint+" "+e.ID)
		return s.SetPicture(ctx, server.OfPerformer, pid, []byte("from the box"))
	}
	if _, err := Import(ctx, &Env{Src: f.src, Dst: f.dst, NoIdentify: true}, f.arrivals); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(filled, []string{dstBox + " pf-1"}) {
		t.Errorf("filled %v", filled)
	}
	got := map[string]string{}
	sc, _ := f.dst.Scene(f.dstIDs["a"])
	for _, p := range sc.Performers {
		got[p.Name] = string(f.dst.Pictures["performer "+p.ID])
	}
	if got["Example Linked"] != "from the box" || got["Example Plain"] != string(png) || got["Example Drawn"] != "" || got["Example Dressed"] != "her own" {
		t.Errorf("pictures %q", got)
	}
	if string(f.dst.Pictures["studio "+sc.Studio.ID]) != string(png) || len(f.dst.Pictures["studio "+sc.Studio.Parent.ID]) != 0 {
		t.Errorf("studios' pictures: %q", f.dst.Pictures)
	}
}
