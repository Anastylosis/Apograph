package journal

import (
	"path"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/local"
)

func TestSettle(t *testing.T) {
	dir, lib := fstest.TempDir(t), fstest.TempDir(t)
	j, err := Open(dir, "run")
	if err != nil {
		t.Fatal(err)
	}
	fs, first, second := local.FS{}, path.Join(lib, "first"), path.Join(lib, "second")
	if err := j.Write(ctx, "source", fs, first, []byte("1")); err != nil {
		t.Fatal(err)
	}
	if err := j.Settle(); err != nil {
		t.Fatal(err)
	}
	if !j.Empty() {
		t.Error("something is left to undo")
	}
	if err := j.Write(ctx, "source", fs, second, []byte("2")); err != nil {
		t.Fatal(err)
	}
	if j.Empty() {
		t.Error("nothing is left to undo")
	}
	j.Abandon()
	steps, err := Undo(ctx, j.Path(), map[string]files.FS{"source": fs}, false)
	if err != nil || len(steps) != 1 {
		t.Fatalf("%+v %v", steps, err)
	}
	if !fstest.Present(first) {
		t.Error("the settled file is gone")
	}
	if fstest.Present(second) {
		t.Error("the second file is still there")
	}
}
