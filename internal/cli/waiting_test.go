package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/memserver"
)

// A video whose metadata the destination refuses stays on the source, and the
// next run finishes it, even though the file is there already.
func TestMetadataLeftBehindIsFinishedNextTime(t *testing.T) {
	w := newWorld(t)
	refuse := true
	first := ""
	w.dst.OnUpdate = func(_ *memserver.Server, id string, u server.SceneUpdate) error {
		if first == "" {
			first = id
		}
		if refuse && id == first {
			return errors.New("refused by the test")
		}
		return nil
	}
	out := w.fails(runAda, "refused by the test")
	if !strings.Contains(out, "quarantined 2") || !strings.Contains(out, "its metadata has not all been brought over yet") {
		t.Errorf("the run:\n%s", out)
	}
	w.ok(words("run --performer Ada"), "1 file of an earlier run still waiting for metadata")
	refuse = false
	w.ok(runAda, "placed 0 files", "quarantined 1")
	w.same("journal", "lock\nmachine-id")
	w.ok(words("run --performer Ada"))
}
