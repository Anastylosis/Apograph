package cli

import (
	"os"
	"path"
	"strings"
	"testing"
)

// A video the destination already has goes to the quarantine, but not
// before the subtitle only the source has is beside the copy.
func TestMoveBringsMissingSubtitle(t *testing.T) {
	w := newWorld(t)
	w.set("kind: cove", "kind: stash")
	w.ok(words("run --performer Ada --copy --commit"), "placed 3 files")
	w.write("catchall/Videos/Solo/two.en.srt", "made later")
	w.ok(words("run --performer Ada"), "two.en.srt, copied over first")
	w.ok(words("run --performer Ada --commit"), "brought 1 subtitle the destination lacked")
	if _, err := os.Stat(path.Join(w.dir, "catchall/Videos/Solo/two.en.srt")); err == nil {
		t.Error("the subtitle stayed on the source")
	}

	// One that differs from the destination's stays, and the run says so.
	w = newWorld(t)
	w.set("kind: cove", "kind: stash")
	w.ok(words("run --performer Ada --copy --commit"), "placed 3 files")
	w.write("catchall/Videos/Solo/one.en.srt", "edited since")
	w.ok(words("run --performer Ada"), "KEEP")
	if out := w.ok(words("run --performer Ada --commit"), "quarantined 3"); !strings.Contains(out, "one.en.srt: its video goes without it") {
		t.Errorf("not reported:\n%s", out)
	}
	if _, err := os.Stat(path.Join(w.dir, "catchall/Videos/Solo/one.en.srt")); err != nil {
		t.Error("the subtitle that differs is gone")
	}
}
