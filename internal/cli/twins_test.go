package cli

import (
	"context"
	"os"
	"path"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/server"
)

// The source also has the very file a better one replaces: it goes in the
// same run, once the new one is in place.
func TestSourceTwinOfAReplacedFile(t *testing.T) {
	w, srcHash, dstHash := newTwins(t)
	small := w.read("curated/" + placedOne)
	w.write("catchall/Videos/Solo/one small.mp4", small)
	w.src.AddScene(server.Scene{Title: "One", Date: "2021-05-06", StashIDs: []server.StashID{{Endpoint: "https://box.test/graphql", ID: "scene-one"}},
		Files: []server.File{{Path: "/media/Videos/Solo/one small.mp4", Size: int64(len(small)), Oshash: dstHash, Phash: "ff00ff00ff00ff00", Duration: 60, Height: 360, Codec: "h264"}}},
		w.solo, []string{w.woman}, nil)

	out := w.ok(words("run --performer Ada"), "REPLACE ", "1 file whose scene is kept in another encode")
	if strings.Contains(out, "KEEP ") {
		t.Errorf("the dry run would keep a file:\n%s", out)
	}
	out = w.ok(runAda, "replaced ", "verified 4 of 4 files; quarantined 4")
	if strings.Contains(out, "kept ") {
		t.Errorf("a file was kept:\n%s", out)
	}
	if got := w.tree("catchall/Videos"); got != "" {
		t.Errorf("left on the source:\n%s", got)
	}
	if got := w.tree("catchall/.quarantine"); !strings.Contains(got, "one small.mp4.apograph-kept.json") {
		t.Errorf("no record of what stands in for it:\n%s", got)
	}
	if found, err := w.dst.ScenesByOshash(context.Background(), []string{srcHash}); err != nil || found[srcHash].Details != "curated" {
		t.Errorf("%+v %v", found, err)
	}
	// It must still be there when the day is purged.
	w.set("quarantine:\n", "quarantine:\n  days: 0\n")
	w.ok(words("quarantine purge"), "would be deleted, 0 kept")
}

// Of two new encodes of a scene the better comes over, under the plain name.
func TestTwoNewEncodes(t *testing.T) {
	w := newWorld(t)
	id := []server.StashID{{Endpoint: "https://box.test/graphql", ID: "scene-one"}}
	for _, sc := range w.src.Scenes() {
		if sc.Title == "One" {
			if err := w.src.UpdateScene(context.Background(), sc.ID, server.SceneUpdate{StashIDs: id}); err != nil {
				t.Fatal(err)
			}
		}
	}
	big := clip("Solo/one 4k.mp4")
	w.write("catchall/Videos/Solo/one 4k.mp4", big)
	w.src.AddScene(server.Scene{Title: "One", Date: "2021-05-06", StashIDs: id, Files: []server.File{{
		Path: "/media/Videos/Solo/one 4k.mp4", Size: int64(len(big)), Oshash: files.OshashBytes([]byte(big)), Phash: "ff00ff00ff00ff00", Duration: 60, Height: 2160, Codec: "h264",
	}}}, w.solo, []string{w.woman}, nil)
	w.ok(words("run --performer Ada"), "3 files to bring over", "1 with another encode of the scene there or coming", "1 file whose scene is kept in another encode")
	w.ok(runAda, "placed 3 files", "quarantined 4")
	if w.read("curated/"+placedOne) != big {
		t.Error("the better file is not in the library")
	}
	if got := w.tree("curated/videos"); strings.Count(got, "One") != 1 {
		t.Errorf("the library has:\n%s", got)
	}
}

func TestRenamedOnTheDestination(t *testing.T) {
	w := newWorld(t)
	w.ok(words("run --performer Ada --copy --commit"), "placed 3 files")
	old := path.Join(w.dir, "curated", placedTwo)
	if err := os.Rename(old, path.Join(path.Dir(old), "Mine.mp4")); err != nil {
		t.Fatal(err)
	}
	w.ok(words("run --performer Ada"), "0 files to bring over", "1 renamed on the destination", "Mine.mp4", "rescan "+path.Dir(old))
	w.ok(runAda, "placed 0 files", "quarantined 2")
	w.has("catchall/Videos", "Solo/two.mp4")
	// Once the server knows, the file is as good as any.
	if err := w.dst.Scan(context.Background(), []string{"/media/videos"}); err != nil {
		t.Fatal(err)
	}
	w.ok(runAda, "quarantined 1")
}
