package report

import (
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/Apograph/internal/meta"
	"github.com/Anastylosis/Apograph/internal/server"
)

func TestWrite(t *testing.T) {
	box := "https://box.rig.test/graphql"
	scenes := []server.Scene{
		{ID: "1", Title: "Ours", Studio: &server.Studio{Name: "Sub", Parent: &server.Studio{Name: "Example Studio"}},
			StashIDs: []server.StashID{{Endpoint: box, ID: "x"}}, Files: []server.File{{Path: "/m/videos/S/a.mp4"}}},
		{ID: "2", Title: "Stranger", Studio: &server.Studio{Name: "Elsewhere"},
			StashIDs: []server.StashID{{Endpoint: box, ID: "y"}}, Files: []server.File{{Path: "/m/videos/E/b.mp4"}}},
		{ID: "3", Files: []server.File{{Path: "/m/videos/F/_unidentified/c.mp4"}}},
	}
	r := &Run{
		Started: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC), Studios: []string{"Example Studio"}, Placed: 3, Renamed: []string{"/m/videos/old.mp4 -> /m/videos/new.mp4"},
		Boxes: []server.Box{{Name: "Box", Endpoint: box}}, UnidentifiedDir: "_unidentified",
		Meta: &meta.Result{
			Phashes: 3, Scenes: scenes,
			New:      []meta.Match{{SceneID: "1", Title: "Ours"}, {SceneID: "2", Title: "Stranger", Studio: "Elsewhere", Path: "/m/videos/E/b.mp4"}},
			Disagree: []meta.Match{{SceneID: "4", Title: "Twice", Dst: []string{"a"}, Src: []string{"b"}}},
			Filled:   []meta.Match{{SceneID: "5", Path: "/m/videos/A/_unidentified/clip.mp4"}},
		},
	}
	if s := r.Suspicious(); len(s) != 1 || s[0].SceneID != "2" {
		t.Fatalf("suspicious %+v", s)
	}
	var b strings.Builder
	if err := Write(&b, r); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"- 5: `clip.mp4`",
		"identified 2 (Box 2), unnamed 1",
		"- 2: Stranger | Elsewhere | `/m/videos/E/b.mp4`",
		"- 4: Twice | destination [a], source [b]",
		"files renamed by the replan: 1",
		"- /m/videos/old.mp4 -> /m/videos/new.mp4",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
