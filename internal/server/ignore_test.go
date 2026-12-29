package server_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/memserver"
)

func TestWithIgnore(t *testing.T) {
	ctx := context.Background()
	m := memserver.New()
	who := m.AddPerformer("Example Performer", "FEMALE")
	st := m.AddStudio("Example Studio", "")
	held := m.AddTag("_Custodian_Quarantine")
	id := []server.StashID{{Endpoint: "box", ID: "s1"}}
	keeper := m.AddScene(server.Scene{StashIDs: id, Files: []server.File{{Path: "/v/keeper.mp4", Oshash: "aaaa"}}}, st, []string{who}, nil)
	m.AddScene(server.Scene{StashIDs: id, Files: []server.File{{Path: "/v/twin.mp4", Oshash: "bbbb"}}}, st, []string{who}, []string{held})
	split := m.AddScene(server.Scene{StashIDs: id, Files: []server.File{
		{Path: "/v/split.mp4", Oshash: "cccc"}, {Path: "/v/_quarantine/split.mp4", Oshash: "dddd"},
	}}, st, []string{who}, nil)
	m.AddScene(server.Scene{Files: []server.File{{Path: "/v/_quarantine/gone.mp4", Oshash: "eeee"}}}, st, []string{who}, nil)

	s := server.WithIgnore(m, server.Ignore{
		Tags: []string{"_custodian_quarantine"},
		Path: func(p string) bool { return strings.HasPrefix(p, "/v/_quarantine/") },
	})
	ids := func(scs []server.Scene) []string {
		var out []string
		for _, sc := range scs {
			out = append(out, sc.ID)
			for _, f := range sc.Files {
				if strings.Contains(f.Path, "_quarantine") {
					t.Errorf("scene %s keeps %s", sc.ID, f.Path)
				}
			}
		}
		slices.Sort(out)
		return out
	}
	want := []string{keeper, split}
	slices.Sort(want)

	byPerformer, err := s.ScenesByPerformer(ctx, "Example Performer")
	if err != nil || !slices.Equal(ids(byPerformer), want) {
		t.Errorf("ScenesByPerformer = %v, %v; want %v", ids(byPerformer), err, want)
	}
	byStudio, err := s.ScenesByStudio(ctx, "Example Studio")
	if err != nil || !slices.Equal(ids(byStudio), want) {
		t.Errorf("ScenesByStudio = %v, %v; want %v", ids(byStudio), err, want)
	}
	all, err := s.AllScenes(ctx)
	if err != nil || !slices.Equal(ids(all), want) {
		t.Errorf("AllScenes = %v, %v; want %v", ids(all), err, want)
	}
	lasting, err := s.ScenesLasting(ctx, []float64{0}, 1)
	if err != nil || !slices.Equal(ids(lasting), want) {
		t.Errorf("ScenesLasting = %v, %v; want %v", ids(lasting), err, want)
	}
	byID, err := s.ScenesByStashID(ctx, []string{"s1"})
	if err != nil || !slices.Equal(ids(byID["s1"]), want) {
		t.Errorf("ScenesByStashID = %v, %v; want %v", ids(byID["s1"]), err, want)
	}
	hashes := []string{"aaaa", "bbbb", "cccc", "dddd", "eeee"}
	byHash, err := s.ScenesByOshash(ctx, hashes)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for h := range byHash {
		got = append(got, h)
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"aaaa", "cccc"}) {
		t.Errorf("ScenesByOshash has %v, want aaaa and cccc", got)
	}
	paths, err := s.OshashPaths(ctx, hashes)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || !slices.Equal(paths["aaaa"], []string{"/v/keeper.mp4"}) || !slices.Equal(paths["cccc"], []string{"/v/split.mp4"}) {
		t.Errorf("OshashPaths = %v", paths)
	}

	if server.WithIgnore(m, server.Ignore{}) != server.Server(m) {
		t.Error("an empty Ignore wraps the server")
	}
}

func TestHeld(t *testing.T) {
	ctx := context.Background()
	m := memserver.New()
	held := m.AddTag("held")
	m.AddScene(server.Scene{Files: []server.File{{Path: "/v/a.mp4", Oshash: "aaaa"}}}, "", nil, nil)
	m.AddScene(server.Scene{Files: []server.File{{Path: "/v/b.mp4", Oshash: "bbbb"}}}, "", nil, []string{held})
	m.AddScene(server.Scene{Files: []server.File{{Path: "/q/c.mp4", Oshash: "cccc"}}}, "", nil, nil)
	s := server.WithIgnore(m, server.Ignore{Tags: []string{"held"}, Path: func(p string) bool { return strings.HasPrefix(p, "/q/") }})
	got, err := server.Held(ctx, s, []string{"aaaa", "bbbb", "cccc", "dddd"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !slices.Equal(got["bbbb"], []string{"/v/b.mp4"}) || !slices.Equal(got["cccc"], []string{"/q/c.mp4"}) {
		t.Errorf("Held = %v, want bbbb and cccc", got)
	}
	if got, err := server.Held(ctx, m, []string{"bbbb"}); err != nil || len(got) != 0 {
		t.Errorf("Held without ignore = %v, %v", got, err)
	}
}
