package plan

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/server"
)

const box = "https://stashbox.rig.test/graphql"

func rules(t *testing.T, edit func(*config.Layout)) Rules {
	t.Helper()
	l := config.Default().Layout
	l.DestRoot = "/lib/videos"
	l.Brands = []string{"Example Network"}
	l.BrandStudios = map[string][]string{"Example Network": {"Claimed Studio"}}
	l.DuplicatesBox = box
	if edit != nil {
		edit(&l)
	}
	r, err := RulesFrom(l)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func paths(t *testing.T) *pathmap.Map {
	m, err := pathmap.New(map[string]string{"/media": "/lib"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func studio(names ...string) *server.Studio {
	var st *server.Studio
	for i := len(names) - 1; i >= 0; i-- {
		st = &server.Studio{Name: names[i], Parent: st}
	}
	return st
}

func file(path, oshash string, height int) server.File {
	return server.File{Path: path, Oshash: oshash, Height: height, Size: 100, Duration: 600}
}

func scene(id, title, date string, st *server.Studio, files ...server.File) server.Scene {
	return server.Scene{ID: id, Title: title, Date: date, Studio: st, Files: files}
}

func dsts(t *testing.T, r Rules, scenes ...server.Scene) map[string]Row {
	t.Helper()
	var in []Input
	for _, sc := range scenes {
		in = append(in, Input{Scene: sc, Fallback: "Fallback"})
	}
	p, err := Make(context.Background(), r, paths(t), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Row{}
	for _, row := range p.Rows {
		out[row.Oshash] = row
	}
	return out
}

func TestNaming(t *testing.T) {
	sc := scene("1", "A Title: Part 2", "2021-03-04", studio("Solo Studio", "Some Parent"),
		file("/media/in/x.MP4", "a1", 1080))
	sc.Code = "AB-123"
	sc.Performers = []server.Performer{
		{Name: "Zed Man", Gender: "MALE"},
		{Name: "Bea", Gender: "FEMALE"},
		{Name: "Ann", Gender: "FEMALE"},
		{Name: "Nonbin", Gender: "NON_BINARY"},
		{Name: "Cat", Gender: "TRANSGENDER_FEMALE"},
	}
	got := dsts(t, rules(t, nil), sc)["a1"]
	want := "/lib/videos/Solo Studio/2021/2021-03-04 - Ann, Bea, Cat +1 - A Title - Part 2 [AB-123].mp4"
	if got.Dst != want || got.Src != "/lib/in/x.MP4" || strings.Join(got.Notes, " ") != "code" {
		t.Fatalf("%+v\nwant %s", got, want)
	}
}

func TestStudioPerformerDropped(t *testing.T) {
	sc := scene("1", "T", "2020-01-01", studio("Jo Example TV"), file("/media/a.mp4", "a", 0))
	sc.Performers = []server.Performer{{Name: "Jo Example", Gender: "FEMALE"}}
	if got := dsts(t, rules(t, nil), sc)["a"].Dst; got != "/lib/videos/Jo Example TV/2020/2020-01-01 - T.mp4" {
		t.Fatal(got)
	}
}

func TestBrands(t *testing.T) {
	got := dsts(t, rules(t, nil),
		scene("1", "T1", "2020-01-01", studio("Sub", "Example Network"), file("/media/1.mp4", "1", 0)),
		scene("2", "T2", "2020-01-01", studio("Claimed Studio", "Unrelated Parent"), file("/media/2.mp4", "2", 0)),
		scene("3", "T3", "2020-01-01", studio("Other", "Not A Brand"), file("/media/3.mp4", "3", 0)),
		scene("4", "T4", "", studio("Example Network"), file("/media/4.mp4", "4", 0)),
	)
	for os, want := range map[string]string{
		"1": "/lib/videos/Example Network/Sub/2020/2020-01-01 - T1.mp4",
		"2": "/lib/videos/Example Network/Claimed Studio/2020/2020-01-01 - T2.mp4",
		"3": "/lib/videos/Other/2020/2020-01-01 - T3.mp4",
		"4": "/lib/videos/Example Network/_undated/T4.mp4",
	} {
		if got[os].Dst != want {
			t.Errorf("%s: %s, want %s", os, got[os].Dst, want)
		}
	}
	if strings.Join(got["4"].Notes, " ") != "undated" {
		t.Error(got["4"].Notes)
	}
}

func TestUnidentified(t *testing.T) {
	got := dsts(t, rules(t, nil),
		scene("1", "", "2020-01-01", studio("Some Studio"), file("/media/incoming/Some Studio/clip one.MP4", "1", 0)),
		scene("2", "Title", "bad", nil, file("/media/incoming/misc/clip: two.mkv", "2", 0)),
		scene("3", "", "", nil, file("/media/videos/Fallback/_unidentified/misc/old.mp4", "3", 0)),
	)
	for os, want := range map[string][2]string{
		"1": {"/lib/videos/Some Studio/_unidentified/incoming/Some Studio/clip one.MP4", "unidentified:no-title"},
		"2": {"/lib/videos/Fallback/_unidentified/incoming/misc/clip - two.mkv", "unidentified:no-studio"},
		"3": {"/lib/videos/Fallback/_unidentified/misc/old.mp4", "unidentified:no-studio/title"},
	} {
		if got[os].Dst != want[0] || strings.Join(got[os].Notes, " ") != want[1] {
			t.Errorf("%s: %s %v", os, got[os].Dst, got[os].Notes)
		}
	}
	if got["3"].Moves() {
		t.Error("an unidentified file in the library moved")
	}
}

func TestFolderCase(t *testing.T) {
	got := dsts(t, rules(t, nil),
		scene("2", "B", "2020-01-01", studio("STUDIO"), file("/media/b.mp4", "b", 0)),
		scene("1", "A", "2020-01-01", studio("Studio"), file("/media/a.mp4", "a", 0)),
	)
	if !strings.HasPrefix(got["b"].Dst, "/lib/videos/Studio/") {
		t.Fatal(got["b"].Dst)
	}
}

func TestCollisions(t *testing.T) {
	st := studio("S")
	got := dsts(t, rules(t, nil),
		scene("1", "Same", "2020-01-01", st, file("/media/x/1.mp4", "cc", 1080)),
		scene("2", "Same", "2020-01-01", st, file("/media/x/2.mp4", "bb", 720)),
		scene("3", "Same", "2020-01-01", st, file("/media/x/3.mp4", "aa", 720)),
	)
	base := "/lib/videos/S/2020/2020-01-01 - Same"
	for os, want := range map[string]string{
		"cc": base + " [1080p].mp4",
		"aa": base + " [720p].mp4",
		"bb": base + " [720p] (2).mp4",
	} {
		if got[os].Dst != want {
			t.Errorf("%s: %s, want %s", os, got[os].Dst, want)
		}
	}
}

func TestCollisionKeepsCurrentNames(t *testing.T) {
	st := studio("S")
	base := "/media/videos/S/2020/2020-01-01 - Same"
	got := dsts(t, rules(t, nil),
		scene("1", "Same", "2020-01-01", st, file(base+" (2).mp4", "aa", 1080)),
		scene("2", "Same", "2020-01-01", st, file(base+".mp4", "bb", 720)),
	)
	if got["aa"].Moves() || got["bb"].Moves() {
		t.Fatalf("renamed: %+v %+v", got["aa"], got["bb"])
	}
}

// Numbers count only the files planned: one whose twin is gone, or left
// out, takes the free name.
func TestNumbersCloseUp(t *testing.T) {
	st := studio("S")
	base := "/media/videos/S/2020/2020-01-01 - Same"
	want := "/lib/videos/S/2020/2020-01-01 - Same"
	got := dsts(t, rules(t, nil), scene("1", "Same", "2020-01-01", st, file(base+" (2).mp4", "aa", 720)))
	if got["aa"].Dst != want+".mp4" {
		t.Errorf("alone: %s", got["aa"].Dst)
	}
	got = dsts(t, rules(t, nil),
		scene("1", "Same", "2020-01-01", st, file(base+" (3).mp4", "aa", 720)),
		scene("2", "Same", "2020-01-01", st, file(base+" (2).mp4", "bb", 720)),
	)
	if got["bb"].Dst != want+".mp4" || got["aa"].Dst != want+" (2).mp4" {
		t.Errorf("two of three: %s, %s", got["bb"].Dst, got["aa"].Dst)
	}
}

func TestTrimKeepsSuffixes(t *testing.T) {
	sc := scene("1", strings.Repeat("long title ", 30), "2020-01-01", studio("S"),
		file("/media/a.mp4", "a", 0), file("/media/b.mp4", "b", 0))
	sc.Code = "X1"
	got := dsts(t, rules(t, nil), sc)
	for _, os := range []string{"a", "b"} {
		name := got[os].Dst[strings.LastIndexByte(got[os].Dst, '/')+1:]
		if len(name) > 180 || !strings.HasSuffix(name, "[X1].mp4") {
			t.Errorf("%d bytes: %s", len(name), name)
		}
	}
	if !strings.HasSuffix(got["b"].Dst, " (file 2) [X1].mp4") {
		t.Error(got["b"].Dst)
	}
}

func TestDuplicateDuration(t *testing.T) {
	mk := func(id, os string, dur float64) server.Scene {
		sc := scene(id, "Dup "+id, "2020-01-01", studio("S"), server.File{Path: "/media/in/" + os + ".mp4", Oshash: os, Duration: dur})
		sc.StashIDs = []server.StashID{{Endpoint: box, ID: "box-scene"}}
		return sc
	}
	var in []Input
	for _, sc := range []server.Scene{mk("1", "good", 601), mk("2", "long", 700), mk("3", "kept", 900)} {
		in = append(in, Input{Scene: sc, Fallback: "F"})
	}
	r := rules(t, func(l *config.Layout) { l.KeepDuplicates = []string{"kept"} })
	p, err := Make(context.Background(), r, paths(t), in, func(_ context.Context, endpoint string, ids []string) (map[string]int, error) {
		if endpoint != box || len(ids) != 1 || ids[0] != "box-scene" {
			t.Errorf("asked %s %v", endpoint, ids)
		}
		return map[string]int{"box-scene": 600}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range p.Rows {
		switch row.Oshash {
		case "long":
			if row.Dst != "/lib/videos/S/_unidentified/in/long.mp4" || row.Notes[0] != "unidentified:dup-duration(700s vs StashDB 600s)" {
				t.Errorf("%+v", row)
			}
		default:
			if strings.Contains(row.Dst, "_unidentified") {
				t.Errorf("%+v", row)
			}
		}
	}
}

func TestDuplicateDestinations(t *testing.T) {
	st := studio("S")
	_, err := Make(context.Background(), rules(t, func(l *config.Layout) { l.Dated = "{studio}/fixed {studio}" }), paths(t), []Input{
		{Scene: scene("1", "A", "2020-01-01", st, file("/media/a.mp4", "a", 0))},
		{Scene: scene("2", "B", "2020-01-01", st, file("/media/b.mp4", "b", 0))},
	}, nil)
	if err != nil {
		t.Fatalf("numbering should resolve this: %v", err)
	}
}

func TestUnmappedPath(t *testing.T) {
	_, err := Make(context.Background(), rules(t, nil), paths(t), []Input{
		{Scene: scene("1", "A", "2020-01-01", studio("S"), file("/elsewhere/a.mp4", "a", 0))},
	}, nil)
	if err == nil || errors.Is(err, ErrDuplicates) {
		t.Fatal(err)
	}
}

func TestCustomTemplate(t *testing.T) {
	sc := scene("1", "Title", "2021-03-04", studio("Sub", "Example Network"), file("/media/a.mp4", "a", 0))
	sc.Code = "C9"
	r := rules(t, func(l *config.Layout) { l.Dated = "{brand}/{year}/{month}/[{code}] {studio} - {title}" })
	if got := dsts(t, r, sc)["a"].Dst; got != "/lib/videos/Example Network/2021/03/[C9] Sub - Title.mp4" {
		t.Fatal(got)
	}
}

func TestTSV(t *testing.T) {
	p := &Plan{Rows: []Row{{SceneID: "1", Src: "/a", Dst: "/b", Notes: []string{"code", "numbered"}, Oshash: "h"}}}
	var b bytes.Buffer
	if err := p.WriteTSV(&b); err != nil {
		t.Fatal(err)
	}
	if b.String() != TSVHeader+"\n1\t/a\t/b\tcode numbered\t\th\t\n" {
		t.Fatalf("%q", b.String())
	}
}
