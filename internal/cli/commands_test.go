package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/steps"
)

const (
	placedOne   = "videos/Net/Solo/2021/2021-05-06 - Ada - One.mp4"
	placedTwo   = "videos/Net/Solo/2022/2022-01-02 - Ada - Two.mp4"
	placedThree = "videos/Ada/_unidentified/Videos/loose/three.mp4"
)

var runAda = words("run --performer Ada --commit")

func (w *world) has(dir string, files ...string) {
	w.t.Helper()
	tree := "\n" + w.tree(dir) + "\n"
	for _, f := range files {
		if !strings.Contains(tree, "\n"+f+"\n") {
			w.t.Errorf("%s lacks %s:%s", dir, f, tree)
		}
	}
}

func (w *world) same(dir, before string) {
	w.t.Helper()
	if got := w.tree(dir); got != before {
		w.t.Errorf("%s holds\n%s\nwant\n%s", dir, got, before)
	}
}

func TestMoveAndRestore(t *testing.T) {
	w := newWorld(t)
	before := w.tree("catchall")
	w.ok(words("run --performer Ada"), "3 files to bring over", "3 new files", "dry run")
	w.same("catchall", before)
	w.same("curated", "")

	w.ok(runAda, "placed 3 files", "verified 3 of 3 files; quarantined 3", "added to the list: performer Ada", "generated for 3 scenes", "links: 3 made")
	w.has("curated", placedOne, placedTwo, placedThree, "videos/Net/Solo/2021/2021-05-06 - Ada - One.en.srt",
		"performers/Ada/Solo/2021-05-06 - One.mp4")
	if got := w.tree("catchall/Videos"); got != "" {
		t.Errorf("the source kept\n%s", got)
	}
	if reports := w.tree("reports"); strings.Count(reports, ".md") != 1 {
		t.Errorf("reports: %s", reports)
	}
	known, _ := w.dst.ScenesByPerformer(context.Background(), "Ada")
	one := titled(known, "One")
	if len(known) != 3 || len(one.Performers) != 1 || one.Studio == nil || one.Studio.Parent.Name != "Net" {
		t.Errorf("the destination knows %+v", known)
	}
	if three := titled(known, "Three"); three.Studio != nil || len(three.Performers) != 1 {
		t.Errorf("of the unnamed file the destination knows %+v", three)
	}

	day := time.Now().Format(steps.DayLayout)
	w.ok(words("quarantine"), day, "4 files", "curated/.quarantine is empty")
	w.ok(words("--json quarantine"), `"side": "source"`)
	w.ok(words("sync"), "1 of 1 entry up to date")
	restore := []string{"quarantine", "restore", day}
	w.ok(restore, "4 files would go back")
	w.ok(append(restore, path.Join(w.dir, "catchall/Videos/loose")), "1 file would go back")
	w.fails(append(restore, "loose/three.mp4"), "give the file's path on its host")
	w.write("catchall/Videos/Solo/two.mp4", "a new file took the name")
	w.ok(append(restore, "--commit"), "SKIP", "3 files back on the source")
	if len(w.src.Scanned) == 0 {
		t.Error("the source was not scanned")
	}
	w.has("catchall/Videos", "Solo/one.mp4", "Solo/one.en.srt", "loose/three.mp4")
	if data, _ := os.ReadFile(path.Join(w.dir, "catchall/Videos/Solo/two.mp4")); string(data) != "a new file took the name" {
		t.Error("restore replaced a file")
	}

	// What was brought back on purpose is left alone, until it is released.
	_ = os.Remove(path.Join(w.dir, "catchall/Videos/Solo/two.mp4"))
	w.ok(runAda, "2 left alone since restored from quarantine", "0 files to bring over", "0 already")
	w.has("catchall/Videos", "Solo/one.mp4", "loose/three.mp4")
	release := []string{"quarantine", "release"}
	w.ok(release, "Solo/one.mp4", "2 files restored")
	w.fails(append(release, "/no/such.mp4"), "no restored file has this path")
	w.ok(append(release, path.Join(w.dir, "catchall/Videos/loose")), "1 file released")
	w.ok(append([]string{"--json"}, release...), "Solo/one.mp4")
	w.ok(runAda, "1 left alone since restored from quarantine", "quarantined 1")
	w.has("catchall/Videos", "Solo/one.mp4")
	if strings.Contains(w.tree("catchall/Videos"), "three.mp4") {
		t.Error("a released file was left alone")
	}
}

func TestCopyRun(t *testing.T) {
	w := newWorld(t)
	before := w.tree("catchall")
	w.ok(words("run --studio Solo --copy --commit --no-list --no-generate"), "placed 2 files", "copy mode: the source keeps them")
	w.same("catchall", before)
	w.fails(words("sync"), "is empty")

	// A move run later verifies what the copy brought, and quarantines it.
	var rep runReport
	if err := json.Unmarshal([]byte(w.ok(words("--json run --studio Solo --move"))), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Present != 2 || len(rep.Move.Checks) != 2 || rep.Verify == 0 || rep.Committed {
		t.Errorf("dry run: %+v", rep)
	}
	w.ok(words("run --studio Solo --move"), "quarantine "+path.Join(w.dir, "catchall/Videos/Solo/one.mp4"), "with ")
	w.ok(words("--json run --studio Solo --move --commit"), `"committed": true`, `"files": 2`)
	w.has("catchall/Videos", "loose/three.mp4")
	if got := w.tree("catchall/Videos"); strings.Contains(got, "Solo") {
		t.Errorf("not quarantined:\n%s", got)
	}
}

// A run cut anywhere leaves both libraries as they were once undone, and
// the next one carries on.
func TestCutAndUndo(t *testing.T) {
	for _, on := range []string{"place: 3/3", "metadata: ", "generate: "} {
		t.Run(on, func(t *testing.T) {
			w := newWorld(t)
			before := w.tree("catchall")
			w.cut(on, runAda, "`apograph undo` reverses")
			w.same("catchall", before)
			w.fails(runAda, "an earlier run did not finish")
			w.fails(words("quarantine purge --commit"), "undo it before purging")
			w.ok(words("doctor"), "warn  local       journal", "warn  destination run marker")
			w.ok(words("undo"), "dry run")
			w.ok(words("--json undo"), `"commit": false`)
			w.ok(words("undo --commit"))
			w.ok(words("undo"), "nothing to undo")
			w.same("catchall", before)
			if got := w.tree("curated/videos"); got != "" {
				t.Errorf("the library has\n%s", got)
			}
			w.ok(runAda, "placed 3 files", "quarantined 3")
			w.has("curated", placedOne, placedTwo, placedThree)
		})
	}
}

// Until the first file is placed there is nothing to undo.
func TestCutWhileCopying(t *testing.T) {
	w := newWorld(t)
	before := w.tree("catchall")
	w.cut("copy: 2/3", runAda, "nothing to undo")
	w.same("catchall", before)
	w.same("journal", "lock\nmachine-id")
	w.ok(words("undo"), "nothing to undo")
	w.ok(runAda, "placed 3 files", "quarantined 3")
	w.has("curated", placedOne, placedTwo, placedThree)
}

func TestCutWhileVerifying(t *testing.T) {
	w := newWorld(t)
	before := w.tree("catchall")
	w.cut("verify: 1/3", runAda, "nothing was quarantined")
	w.same("catchall", before)
	w.has("curated", placedOne, placedTwo, placedThree)
	w.ok(words("undo"), "nothing to undo")
	w.ok(runAda, "placed 0 files", "verified 3 of 3 files; quarantined 3")
}

// Cut while the originals go to quarantine, an undo puts those back and
// leaves the verified copies where they are.
func TestCutWhileQuarantining(t *testing.T) {
	w := newWorld(t)
	before := w.tree("catchall")
	w.cut("quarantine: 3/3", runAda, "`apograph undo` reverses")
	if w.tree("catchall/Videos") != "" {
		t.Fatal("the cut came too early for this test")
	}
	w.ok(words("undo"), "would move ", "dry run")
	w.ok(words("undo --commit"))
	w.same("catchall", before)
	w.has("curated", placedOne, placedTwo, placedThree)
	w.ok(runAda, "placed 0 files", "verified 3 of 3 files; quarantined 3")
}

// Another computer moving files off the same source, for a destination of
// its own, keeps a move out, and nothing else.
func TestSourceInUse(t *testing.T) {
	w := newWorld(t)
	const held = "catchall/.quarantine/" + markerName
	w.write(held, `{"host":"elsewhere","machine":"m","command":"run"}`)
	w.fails(runAda, "elsewhere holds")
	if fstest.Present(path.Join(w.dir, "curated/incoming", markerName)) {
		t.Error("the refused run left its marker on the destination")
	}
	w.fails(words("quarantine purge --commit"), "elsewhere holds")
	w.ok(words("doctor"), "warn  source      run marker")
	w.ok(words("run --performer Ada --copy --commit"), "placed 3 files")
	if err := os.Remove(path.Join(w.dir, held)); err != nil {
		t.Fatal(err)
	}
	w.ok(runAda, "quarantined 3")
	if fstest.Present(path.Join(w.dir, held)) {
		t.Error("the run left its marker on the source")
	}
}

func TestLostHost(t *testing.T) {
	w := newWorld(t)
	before := w.tree("catchall")
	out := &cutter{on: "metadata: ", then: func() { w.dstH.down = true }}
	if err := w.start(context.Background(), out, runAda...); err == nil || !strings.Contains(err.Error(), "`apograph undo` reverses") {
		t.Fatalf("%v\n%s", err, out)
	}
	w.fails(words("undo --commit"), "destination host")
	w.fails(words("doctor"), "doctor found problems")
	w.dstH.down = false
	w.ok(words("undo --commit"))
	w.same("catchall", before)
	w.ok(runAda, "placed 3 files")

	w.srcH.down = true
	w.fails(words("run --performer Ada"), "source host")
	w.fails(words("quarantine"), "source host")
}

func TestPurge(t *testing.T) {
	w := newWorld(t)
	w.ok(words("quarantine purge"), "nothing in quarantine is older")
	w.ok(words("run --performer Ada --copy --commit"))
	have := clip("Solo/one.mp4")
	old := "catchall/.quarantine/2000-01-01/old/"
	w.write(old+"gone.mp4", have)
	w.write(old+"kept.mp4", clip("nowhere else"))
	w.ok(words("quarantine"), "purge deletes it")
	w.ok(words("quarantine purge"), "delete ", "gone.mp4", "KEEP ", "1 file ", "1 kept", "dry run")
	w.ok(words("--json quarantine purge"), `"committed": false`)
	w.has(old, "gone.mp4", "kept.mp4")

	w.write("curated/incoming/.apograph-run", `{"host":"elsewhere","machine":"m","command":"run"}`)
	w.fails(words("quarantine purge --commit"), "elsewhere holds")
	if err := os.Remove(path.Join(w.dir, "curated/incoming/.apograph-run")); err != nil {
		t.Fatal(err)
	}
	w.ok(words("quarantine purge --commit"), "deleted 1 file ", "1 kept")
	w.same(old, "kept.mp4")
}

// addPhotos gives Ada a photo set.
func (w *world) addPhotos() {
	w.t.Helper()
	var zipped bytes.Buffer
	z := zip.NewWriter(&zipped)
	for _, name := range []string{"1.jpg", "2.jpg", "3.jpg", "4.jpg", "5.jpg"} {
		f, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			w.t.Fatal(err)
		}
		_, _ = f.Write([]byte(strings.Repeat("an image", 9000)))
	}
	if err := z.Close(); err != nil {
		w.t.Fatal(err)
	}
	w.write("catchall/Videos/Ada/set.zip", zipped.String())
}

func TestExtrasOfARun(t *testing.T) {
	w := newWorld(t)
	hash := w.src.Scenes()[0].Files[0].Oshash
	w.write("generated-source/screenshots/"+hash+".mp4", "a preview")
	w.write("generated-source/vtt/"+hash+"_sprite.jpg", "a sprite")
	w.addPhotos()
	w.ok(words("run --performer Ada"), "photo sets: 1 to bring over")
	w.ok(runAda, "photo sets: 1 placed", "previews: 2 files copied")
	w.has("generated-destination", "screenshots/"+hash+".mp4", "vtt/"+hash+"_sprite.jpg")
	w.has("curated/photos", "Ada/set.zip")
	w.ok(words("run --performer Ada"), "1 already on the destination")
}

func titled(scenes []server.Scene, title string) server.Scene {
	for _, sc := range scenes {
		if sc.Title == title {
			return sc
		}
	}
	return server.Scene{}
}

func TestReplanAndUnmatch(t *testing.T) {
	w := newWorld(t)
	w.ok(words("run --performer Ada --copy --commit"))
	found, err := w.dst.ScenesByPerformer(context.Background(), "Ada")
	if err != nil {
		t.Fatal(err)
	}
	title, one := "One Renamed", titled(found, "One").ID
	if err := w.dst.UpdateScene(context.Background(), one, server.SceneUpdate{Title: &title}); err != nil {
		t.Fatal(err)
	}
	renamed := "videos/Net/Solo/2021/2021-05-06 - Ada - One Renamed.mp4"
	w.ok(words("replan"), "1 of 3 files would be renamed")
	w.ok(words("--json replan --performer Ada"), renamed)
	w.ok(words("replan --performer Ada --commit"), "renamed 1 file")
	w.has("curated", renamed)
	w.ok(words("--json replan --commit"), `"committed": true`)

	// The video's link and its subtitle's.
	w.ok(words("links"), "2 made", "2 removed", "0 skipped: file not readable", "dry run")
	w.ok(words("links --list"), "make    "+w.dir+"/curated/performers/Ada/Solo/2021-05-06 - One Renamed.mp4\n        -> "+w.dir, "remove  "+w.dir)
	w.ok(words("links --commit"), "2 made", "2 removed")
	w.has("curated/performers", "Ada/Solo/2021-05-06 - One Renamed.en.srt")
	w.ok(words("links"), "0 made, 0 re-pointed, 0 removed, 3 unchanged")
	w.has("curated/performers", "Ada/Solo/2021-05-06 - One Renamed.mp4")
	w.ok(words("--json links"), `{`)

	w.ok([]string{"unmatch", one}, "would clear scene "+one, "title: One Renamed", "studio: Solo", "performers: Ada", "tags: outdoor", "One Renamed.mp4")
	w.fails(words("unmatch 999"), "scene 999")
	w.ok([]string{"--json", "unmatch", one}, `"committed": false`)
	w.ok([]string{"unmatch", "--commit", one}, "cleared scene "+one, "deleted tag outdoor")
	w.fails(words("unmatch --commit 999"), "scene 999")
	w.fails(words("--json unmatch --commit 999"), "scene 999")
	w.has("curated", renamed)
}

func TestFlatten(t *testing.T) {
	w := newWorld(t)
	group := w.dst.AddStudio("Group", "")
	child := w.dst.AddStudio("Child", group)
	w.dst.AddScene(server.Scene{Title: "x"}, child, nil, nil)
	w.ok(words("flatten"), "Child: parent Group -> none", "delete Group", "dry run")
	w.ok(words("--json flatten"), "Group")
	w.ok(words("run --performer Ada"), "flatten would change studios")
	w.ok(words("flatten --commit"), "delete Group")
	w.ok(words("flatten"), "flat already")
}

func TestLists(t *testing.T) {
	w := newWorld(t)
	w.ok(words("--json list"), "[]")
	w.fails(words("list add"), "name something")
	w.ok(words("list add --performer Ada --fallback Ada_files --studio Solo"), "performer Ada  (fallback Ada_files)", "2 added")
	w.ok(words("--json list add --performer Ada"), "[]")
	w.ok(words("list"), "  1  performer Ada", "  2  studio Solo")
	w.ok(words("run --entry 2"), "2 files to bring over")
	w.ok(words("plan --side source --entry 1 --studio Solo"), "3 scenes")
	w.fails(words("run --entry 3"), "the list has entries 1 to 2")
	w.fails(words("run --entry 0"), "the list has entries 1 to 2")
	w.fails(words("list add --entry 1"), "unknown flag")
	w.write("batches/first/selection.json", `{"performers": ["Eve"], "studios": ["Solo"]}`)
	batches := path.Join(w.dir, "batches")
	w.ok([]string{"import-batches", batches, "--dry-run"}, "performer Eve", "nothing written")
	w.ok([]string{"import-batches", batches}, "1 entry added", "1 already listed")
	w.ok([]string{"--json", "import-batches", batches}, "[]")
	w.fails([]string{"import-batches", path.Join(w.dir, "catchall")}, "no batches")

	w.ok(words("sync"), "performer Ada: 3 files", "studio Solo: 2 files", "the source has no performer Eve", "0 of 2 entries up to date")
	w.ok(words("sync --commit --copy"), "placed 3 files")
	w.fails(words("run --performer Eve"), "not found")

	w.set("list: list.yaml", `list: ""`)
	for _, args := range []string{"list", "list add --performer Ada", "import-batches x", "sync", "plan"} {
		w.fails(words(args), "sets no list file")
	}
}

func TestPlanCommand(t *testing.T) {
	w := newWorld(t)
	w.ok(words("plan --side source --performer Ada"), "2021-05-06 - Ada - One.mp4", "3 scenes, 3 files, 3 to move")
	w.ok(words("--json plan --side source --studio Solo"), `"destination"`)
	out := path.Join(w.dir, "plan.tsv")
	w.ok([]string{"plan", "--side", "source", "--performer", "Ada", "-o", out})
	if data, err := os.ReadFile(out); err != nil || strings.Count(string(data), "\n") != 4 {
		t.Errorf("%v\n%s", err, data)
	}
	w.fails(words("plan --side both --performer Ada"), "--side must be")
	w.fails(words("plan --performer Ada"), "not found")
	w.ok(words("list add --performer Ada"))
	w.ok(words("plan"), "the destination has no performer Ada")
}

func TestRefusals(t *testing.T) {
	const srcSSH, dstSSH = "ssh: {host: source.test, user: nas}", "ssh: {host: destination.test, user: nas}"
	for name, tc := range map[string]struct{ old, now, args, want string }{
		"both modes":      {"", "", "run --performer Ada --copy --move", "do not go together"},
		"no quarantine":   {"  dir: DIR/catchall/.quarantine\n", "", "run --performer Ada --move", "needs quarantine.dir"},
		"no root":         {"  dest_root: DIR/curated/videos\n", "", "run --performer Ada", "dest_root is not set"},
		"replan no root":  {"  dest_root: DIR/curated/videos\n", "", "replan --performer Ada", "dest_root is not set"},
		"plan no root":    {"  dest_root: DIR/curated/videos\n", "", "plan --performer Ada", "dest_root is not set"},
		"no staging":      {"  staging: DIR/curated/incoming\n", "", "run --performer Ada", "staging is not set"},
		"no source host":  {srcSSH, "ssh: {}", "run --performer Ada", "are both needed"},
		"replan no host":  {dstSSH, "ssh: {}", "replan --performer Ada --commit", "ssh.host is needed"},
		"links no host":   {dstSSH, "ssh: {}", "links", "ssh.host is needed"},
		"no links":        {"  links: DIR/curated/performers\n", "", "links", "extras.links is not set"},
		"unknown box":     {"  brands: [Net]\n", "  brands: [Net]\n  duplicates_box: https://box.test/graphql\n", "run --performer Ada", "is not in identify.stash_boxes"},
		"excluded nobody": {"", "", "run --performer Ada --exclude-file beef", "no selected file has this path"},
		"bad day":         {"", "", "quarantine restore yesterday", "yesterday"},
		"no such day":     {"", "", "quarantine restore 2001-01-01 --commit", "2001-01-01"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			if tc.old != "" {
				w.set(strings.ReplaceAll(tc.old, "DIR", w.dir), tc.now)
			}
			w.fails(words(tc.args), tc.want)
			// Nothing was begun, so nothing is left to undo.
			w.ok(words("undo"), "nothing to undo")
			w.same("curated", "")
		})
	}

	w := newWorld(t)
	w.dstH.full = 1000
	w.ok(words("run --performer Ada"), "3 files to bring over")
	w.fails(runAda, "staging has 1000 B free")
	w.ok(words("undo"), "nothing to undo")
	w.config = path.Join(w.dir, "none.yaml")
	for _, args := range []string{"run --performer Ada", "sync", "undo", "links", "flatten", "replan", "unmatch 1", "plan", "list", "list add --studio x", "import-batches x", "doctor", "quarantine", "quarantine purge", "quarantine restore 2001-01-01"} {
		w.fails(words(args), "apograph config init")
	}
}

func TestExcludedFile(t *testing.T) {
	w := newWorld(t)
	three := path.Join(w.dir, "catchall/Videos/loose/three.mp4")
	w.ok([]string{"run", "--performer", "Ada", "--commit", "--exclude-file", three}, "1 left out by exclude", "placed 2 files")
	w.has("catchall/Videos", "loose/three.mp4")
}
