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

// newTwins is a world whose destination has the source's scene One in a
// smaller encode, at the name the source's would get.
func newTwins(t *testing.T) (w *world, srcHash, dstHash string) {
	t.Helper()
	w = newWorld(t)
	ctx := context.Background()
	id := []server.StashID{{Endpoint: "https://box.test/graphql", ID: "scene-one"}}
	for _, sc := range w.src.Scenes() {
		if sc.Title == "One" {
			srcHash = sc.Files[0].Oshash
			if err := w.src.UpdateScene(ctx, sc.ID, server.SceneUpdate{StashIDs: id}); err != nil {
				t.Fatal(err)
			}
		}
	}
	small := clip("small")[:80<<10]
	dstHash = files.OshashBytes([]byte(small))
	w.write("curated/"+placedOne, small)
	solo := w.dst.AddStudio("Solo", w.dst.AddStudio("Net", ""))
	w.dst.AddScene(server.Scene{Title: "One", Date: "2021-05-06", Details: "curated", StashIDs: id, Files: []server.File{{
		Path: "/media/" + placedOne, Size: int64(len(small)), Oshash: dstHash, Phash: "ff00ff00ff00ff00", Duration: 60, Height: 360, Codec: "h264",
	}}}, solo, []string{w.dst.AddPerformer("Ada", "FEMALE")}, nil)
	return w, srcHash, dstHash
}

func (w *world) read(rel string) string {
	w.t.Helper()
	data, err := os.ReadFile(path.Join(w.dir, rel))
	if err != nil {
		w.t.Fatal(err)
	}
	return string(data)
}

func TestUndecidedEncode(t *testing.T) {
	w, srcHash, dstHash := newTwins(t)
	w.set("mode: move\n", "mode: move\nsame_scene: {mode: ask}\n")
	small := w.read("curated/" + placedOne)
	w.ok(words("run --performer Ada"), "in another encode; both files are left alone", "keep_destination: {\""+srcHash+"\": \""+dstHash+"\"}",
		"keep_source: [\""+srcHash+"\"]", "720p", "360p")
	w.ok(words("sync --help"))
	w.ok(words("run --performer Ada --commit"), "placed 2 files")
	w.has("catchall/Videos", "Solo/one.mp4")
	if w.read("curated/"+placedOne) != small {
		t.Error("an undecided file was replaced")
	}
	w.ok(words("sync"), "performer Ada: 0 files (0 B to copy), 1 waiting for a decision")
	for _, r := range strings.Fields(w.tree("reports")) {
		if got := w.read("reports/" + r); !strings.Contains(got, srcHash) {
			t.Errorf("the report does not name the pair:\n%s", got)
		}
	}
}

func TestKeepDestination(t *testing.T) {
	w, srcHash, dstHash := newTwins(t)
	w.set("mode: move\n", "mode: move\nsame_scene: {mode: ask, keep_destination: {"+srcHash+": "+dstHash+"}}\n")
	w.ok(words("run --performer Ada --copy"), "another encode of the scene is kept: 1 file")
	w.ok(words("run --performer Ada"), "the destination keeps another encode of the scene", "1 file whose scene is kept in another encode")
	small := w.read("curated/" + placedOne)
	w.ok(runAda, "placed 2 files", "quarantined 3")
	if w.read("curated/"+placedOne) != small {
		t.Error("the kept file changed")
	}
}

func TestReplaceEncode(t *testing.T) {
	w, srcHash, dstHash := newTwins(t)
	w.set("mode: move\n", "mode: move\nsame_scene: {mode: ask, keep_source: ["+srcHash+"]}\n")
	small, big := w.read("curated/"+placedOne), w.read("catchall/Videos/Solo/one.mp4")
	before, library := w.tree("catchall"), w.tree("curated")

	w.ok(words("run --performer Ada"), "REPLACE ", "it gets its final name once the replaced file's is free")
	w.same("curated", library)

	// Cut after the old file made way: undo puts it back.
	w.cut("generate: ", runAda, "`apograph undo` reverses")
	w.ok(words("undo --commit"))
	w.same("catchall", before)
	if w.read("curated/"+placedOne) != small {
		t.Fatal("undo did not bring the replaced file back")
	}
	if got := w.tree("curated/.quarantine"); got != "" {
		t.Errorf("undo left in quarantine:\n%s", got)
	}

	w.ok(runAda, "placed 3 files", "replaced ", "destination's quarantine")
	if w.read("curated/"+placedOne) != big {
		t.Error("the better file did not take the name")
	}
	if got := w.tree("curated/.quarantine"); !strings.Contains(got, "2021-05-06 - Ada - One.mp4") {
		t.Errorf("the replaced file is not in quarantine:\n%s", got)
	}
	found, err := w.dst.ScenesByOshash(context.Background(), []string{srcHash, dstHash})
	if err != nil || found[srcHash].Details != "curated" {
		t.Errorf("the curated scene lost its metadata or file: %+v %v", found, err)
	}
	if _, still := found[dstHash]; still {
		t.Error("the server still lists the replaced file")
	}

	// The name is taken now, so a restore skips it.
	days := strings.SplitN(w.tree("curated/.quarantine"), "/", 2)
	restore := []string{"quarantine", "restore", "--destination", days[0]}
	w.ok(restore, "SKIP", "0 files would go back")
	if err := os.Remove(path.Join(w.dir, "curated", placedOne)); err != nil {
		t.Fatal(err)
	}
	if err := w.dst.ForgetFiles(context.Background(), found[srcHash].Files); err != nil {
		t.Fatal(err)
	}
	w.ok(append(restore, "--commit"), "1 file back on the destination")
	if w.read("curated/"+placedOne) != small {
		t.Error("restore did not bring the replaced file back")
	}
}
