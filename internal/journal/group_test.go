package journal

import (
	"context"
	"errors"
	"os"
	"path"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/local"
)

func TestGroup(t *testing.T) {
	ctx, dir := context.Background(), fstest.TempDir(t)
	p := func(rel string) string { return path.Join(dir, rel) }
	for _, n := range []string{"in/a", "in/b", "in/c", "in/old", "out/Taken"} {
		if err := os.MkdirAll(path.Dir(p(n)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p(n), []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	j, err := Open(fstest.TempDir(t), "test")
	if err != nil {
		t.Fatal(err)
	}
	fs := local.FS{}
	errs := j.Group(ctx, "x", fs, files.NewListings(fs), []files.Act{
		{Op: files.ActMove, From: p("in/a"), To: p("out/new/deep/a")},
		{Op: files.ActMove, From: p("in/b"), To: p("out/taken")},
		// The first act of this group has the name, in another case.
		{Op: files.ActLink, From: p("in/c"), To: p("out/new/deep/A")},
		{Op: files.ActRemove, From: p("in/old")},
		{Op: files.ActLink, From: p("in/c"), To: p("in/old")},
		{Op: files.ActWrite, To: p("out/new/note"), Data: []byte("note")},
		{Op: files.ActMove, From: p("in/none"), To: p("out/none")},
	})
	for i, want := range []error{nil, files.ErrExist, files.ErrExist, nil, nil, nil, files.ErrNotExist} {
		if !errors.Is(errs[i], want) {
			t.Errorf("act %d: %v, want %v", i, errs[i], want)
		}
	}
	_, entries, err := Read(j.Path())
	if err != nil || len(entries) != 4 {
		t.Fatalf("%+v %v", entries, err)
	}
	if e := entries[0]; !e.Done || len(e.Created) != 2 || entries[2].Created != nil || !entries[3].Failed || entries[3].Done {
		t.Errorf("%+v", entries)
	}
	j.Abandon()
	if _, err := Undo(ctx, j.Path(), map[string]files.FS{"x": fs}, false); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"in/a", "in/b", "in/c", "out/Taken"} {
		if b, err := os.ReadFile(p(n)); err != nil || string(b) != n {
			t.Errorf("%s: %q %v", n, b, err)
		}
	}
	if fstest.Present(p("out/new")) || fstest.Present(p("in/old")) {
		t.Error("undo left what the group made")
	}
}
