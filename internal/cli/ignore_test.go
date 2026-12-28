package cli

import (
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/server"
)

const ignoreConfig = "ignore: {tags: [_custodian_quarantine], paths: [DIR/curated/videos/_quarantine]}\nlist: list.yaml"

func (w *world) ignore() {
	w.t.Helper()
	w.set("list: list.yaml", strings.ReplaceAll(ignoreConfig, "DIR", w.dir))
}

// addDestination puts a file on the destination's disk and a scene for it
// on its server.
func (w *world) addDestination(rel, data string, sc server.Scene, studio string, performers, tags []string) string {
	w.write("curated/"+rel, data)
	sc.Files = []server.File{{
		Path: "/media/" + rel, Size: int64(len(data)), Oshash: files.OshashBytes([]byte(data)),
		Phash: "ff00ff00ff00ff00", Duration: 60, Height: 720, Codec: "h264",
	}}
	return w.dst.AddScene(sc, studio, performers, tags)
}

// A duplicate finder's quarantine inside the library: its files are left
// out of replan, so the keeper drops its " (2)".
func TestReplanIgnores(t *testing.T) {
	w := newWorld(t)
	net := w.dst.AddStudio("Net", "")
	solo := w.dst.AddStudio("Solo", net)
	ada := w.dst.AddPerformer("Ada", "FEMALE")
	held := w.dst.AddTag("_custodian_quarantine")
	one := server.Scene{Title: "One", Date: "2021-05-06"}
	dir := "videos/Net/Solo/2021/"
	w.addDestination(dir+"2021-05-06 - Ada - One (2).mp4", clip("keeper"), one, solo, []string{ada}, nil)
	w.addDestination("videos/_quarantine/videos/Net/Solo/2021/2021-05-06 - Ada - One.mp4", clip("twin"), one, solo, []string{ada}, []string{held})
	w.addDestination("videos/_quarantine/stray.mp4", clip("stray"), server.Scene{Title: "Stray", Date: "2020-01-01"}, solo, []string{ada}, nil)

	out := w.ok(words("replan --performer Ada"))
	if !strings.Contains(out, "_quarantine") {
		t.Fatalf("without ignore, replan leaves the quarantine alone:\n%s", out)
	}

	w.ignore()
	out = w.ok(words("replan --performer Ada"), "1 of 1 file would be renamed", dir+"2021-05-06 - Ada - One.mp4")
	if strings.Contains(out, "_quarantine") {
		t.Errorf("replan plans quarantined files:\n%s", out)
	}
	w.ok(words("replan --performer Ada --commit"), "renamed 1 file")
	w.has("curated", dir+"2021-05-06 - Ada - One.mp4",
		"videos/_quarantine/videos/Net/Solo/2021/2021-05-06 - Ada - One.mp4", "videos/_quarantine/stray.mp4")

	w.ok(words("links --commit"), "1 made")
	if links := w.tree("curated/performers"); strings.Contains(links, "Stray") || !strings.Contains(links, "One.mp4") {
		t.Errorf("links:\n%s", links)
	}
}

// A source file whose only destination copy another tool holds is neither
// brought over again nor quarantined.
func TestRunLeavesHeldFiles(t *testing.T) {
	w := newWorld(t)
	w.addDestination("videos/_quarantine/one.mp4", clip("Solo/one.mp4"), server.Scene{}, "", nil, nil)
	w.ok(words("run --performer Ada"), "1 already on the destination")

	w.ignore()
	w.ok(words("run --performer Ada"), "2 files to bring over", "0 already on the destination",
		"1 held on the destination by another tool", "HELD", "videos/_quarantine/one.mp4")
	w.ok(words("run --performer Ada --commit"))
	w.has("catchall", "Videos/Solo/one.mp4")
	if strings.Contains(w.tree("curated/videos"), "Ada - One") {
		t.Errorf("the held file came over again:\n%s", w.tree("curated/videos"))
	}
}

// Purge does not count a copy another tool holds as the destination's.
func TestPurgeHeld(t *testing.T) {
	w := newWorld(t)
	w.write("catchall/.quarantine/2000-01-01/old/one.mp4", clip("Solo/one.mp4"))
	w.addDestination("videos/_quarantine/one.mp4", clip("Solo/one.mp4"), server.Scene{}, "", nil, nil)
	w.ok(words("quarantine purge"), "delete ", "1 file ", "0 kept")
	w.ignore()
	w.ok(words("quarantine purge"), "KEEP ", "held by another tool", "0 files ", "1 kept")
}
