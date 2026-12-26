package journal

import (
	"context"
	"os"
	"path"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/local"
)

// foldFS is a folder on a disk that ignores case, as on a Mac.
type foldFS struct{ local.FS }

func (f foldFS) real(p string) string {
	entries, _ := f.ReadDir(ctx, path.Dir(p))
	for _, e := range entries {
		if strings.EqualFold(e.Name, path.Base(p)) {
			return path.Join(path.Dir(p), e.Name)
		}
	}
	return p
}

func (f foldFS) Stat(ctx context.Context, p string) (files.Info, error) {
	return f.FS.Stat(ctx, f.real(p))
}
func (f foldFS) Remove(ctx context.Context, p string) error { return f.FS.Remove(ctx, f.real(p)) }
func (f foldFS) Link(ctx context.Context, from, to string) error {
	return f.FS.Link(ctx, f.real(from), f.real(to))
}

// A change of case, cut after each of its steps, on a disk where both
// spellings are one file: undo must never take that file for a second link.
func TestUndoCaseChangeFoldedDisk(t *testing.T) {
	for name, left := range map[string][]string{
		"not started":         {"a.mp4"},
		"first link":          {"a.mp4", "A.mp4.apograph-case"},
		"old name removed":    {"A.mp4.apograph-case"},
		"new name linked":     {"A.mp4", "A.mp4.apograph-case"},
		"done, not marked so": {"A.mp4"},
	} {
		dir := fstest.TempDir(t)
		first := path.Join(dir, left[0])
		put(t, first, "x")
		for _, n := range left[1:] {
			if err := os.Link(first, path.Join(dir, n)); err != nil {
				t.Fatal(err)
			}
		}
		j, err := Open(fstest.TempDir(t), "test")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := j.Begin(Entry{Op: OpMove, Side: "d", From: path.Join(dir, "a.mp4"), To: path.Join(dir, "A.mp4")}); err != nil {
			t.Fatal(err)
		}
		j.Abandon()
		_, err = Undo(ctx, j.Path(), map[string]files.FS{"d": foldFS{}}, false)
		entries, _ := os.ReadDir(dir)
		if err != nil || len(entries) != 1 || entries[0].Name() != "a.mp4" {
			t.Errorf("%s: left %v, %v", name, entries, err)
		}
	}
}
