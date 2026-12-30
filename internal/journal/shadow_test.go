package journal

import (
	"path"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/local"
)

// A file placed and then renamed in one run is reversed in two steps, of
// which the second finds it only where the first put it. A dry run must see
// that too, and one that will fail must say so.
func TestDryRunOfAChain(t *testing.T) {
	dir, lib := fstest.TempDir(t), fstest.TempDir(t)
	fs := local.FS{}
	p := func(rel string) string { return path.Join(lib, rel) }
	put(t, p("in/a.mp4"), "a")
	j, err := Open(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range [][2]string{{"in/a.mp4", "videos/S/a.mp4"}, {"videos/S/a.mp4", "videos/S/b.mp4"}, {"videos/S/b.mp4", "videos/S/B.mp4"}} {
		if err := j.Move(ctx, "destination", fs, p(m[0]), p(m[1])); err != nil {
			t.Fatal(err)
		}
	}
	j.Abandon()
	left, _ := Unfinished(dir)
	sides := map[string]files.FS{"destination": fs}
	planned, err := Undo(ctx, left[0], sides, true)
	if err != nil || len(planned) != 3 || planned[2].Action != "would move "+p("videos/S/a.mp4")+" back to "+p("in/a.mp4") {
		t.Fatalf("%+v %v", planned, err)
	}
	if !present(t, p("videos/S/B.mp4")) || present(t, p("in/a.mp4")) {
		t.Fatal("the dry run moved something")
	}

	put(t, p("in/a.mp4"), "someone else's")
	if planned, err = Undo(ctx, left[0], sides, true); err == nil || !strings.Contains(planned[len(planned)-1].Err.Error(), "differ") {
		t.Errorf("the dry run promises what fails: %+v %v", planned, err)
	}
}
