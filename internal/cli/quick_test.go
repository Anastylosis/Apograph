package cli

import (
	"strings"
	"testing"
)

// With verify.checksum copied, files the destination already had are
// quarantined without a sha256; one a run copies still gets it.
func TestQuickChecks(t *testing.T) {
	w := newWorld(t)
	w.ok(words("run --performer Ada --copy --commit"), "placed 3 files")
	w.set("mode: move\n", "mode: move\nverify: {checksum: copied}\n")
	w.ok(words("run --performer Ada"), "once their oshash, computed again on both disks, matches")

	// The sum of a file is only wrong when it is asked for.
	w.srcH.badSums = true
	w.ok(words("run --performer Ada --commit"), "quarantined 3")

	w = newWorld(t)
	w.set("mode: move\n", "mode: move\nverify: {checksum: copied}\n")
	w.srcH.badSums = true
	if out := w.ok(words("run --performer Ada --commit"), "quarantined 0"); !strings.Contains(out, "contents differ") {
		t.Errorf("the copied files got no sha256:\n%s", out)
	}

	// With none, not even that one gets it.
	w = newWorld(t)
	w.set("mode: move\n", "mode: move\nverify: {checksum: none}\n")
	w.srcH.badSums = true
	if out := w.ok(words("run --performer Ada")); strings.Contains(out, "the checksums read") {
		t.Errorf("the dry run counts checksums:\n%s", out)
	}
	w.ok(words("run --performer Ada --commit"), "quarantined 3")
}
