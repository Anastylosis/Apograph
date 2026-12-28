package cli

import (
	"testing"

	"github.com/Anastylosis/Apograph/internal/server"
)

// The server spells the brand in capitals, the disk does not: the folder
// on disk wins, in the dry run as in the commit.
func TestReplanKeepsFolderSpelling(t *testing.T) {
	w := newWorld(t)
	brand := w.dst.AddStudio("NET", "")
	solo := w.dst.AddStudio("Solo", brand)
	ada := w.dst.AddPerformer("Ada", "FEMALE")
	dir := "videos/Net/Solo/2021/"
	w.addDestination(dir+"2021-05-06 - Ada - One.mp4", clip("one"), server.Scene{Title: "One", Date: "2021-05-06"}, solo, []string{ada}, nil)
	w.addDestination(dir+"old name.mp4", clip("two"), server.Scene{Title: "Two", Date: "2021-07-08"}, solo, []string{ada}, nil)

	w.ok(words("replan --performer Ada"), "1 of 2 files would be renamed", dir+"2021-07-08 - Ada - Two.mp4")
	w.ok(words("replan --performer Ada --commit"), "renamed 1 file")
	w.same("curated", dir+"2021-05-06 - Ada - One.mp4\n"+dir+"2021-07-08 - Ada - Two.mp4")
	w.ok(words("replan --performer Ada"), "2 files planned, all already named so")
}
