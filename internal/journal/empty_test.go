package journal

import (
	"errors"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
)

func TestEmpty(t *testing.T) {
	j, err := Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer j.Abandon()
	do := func(err error) {
		_ = j.Do(Entry{Op: OpMove, Side: "source", From: "/a", To: "/b"}, func() error { return err })
	}
	if !j.Empty() {
		t.Error("new, and not empty")
	}
	if do(files.ErrNotDone); !j.Empty() {
		t.Error("what was not done needs no undo")
	}
	if do(errors.New("who knows")); j.Empty() {
		t.Error("an operation that may have been done counts")
	}
}
