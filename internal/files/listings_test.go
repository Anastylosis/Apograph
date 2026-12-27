package files_test

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/local"
)

// countFS counts round trips.
type countFS struct {
	local.FS
	stats, lists atomic.Int64
}

func (c *countFS) Stat(ctx context.Context, p string) (files.Info, error) {
	c.stats.Add(1)
	return c.FS.Stat(ctx, p)
}

func (c *countFS) ReadDir(ctx context.Context, p string) ([]files.Info, error) {
	c.lists.Add(1)
	return c.FS.ReadDir(ctx, p)
}

func TestListings(t *testing.T) {
	ctx := context.Background()
	fs, dir := &countFS{}, fstest.TempDir(t)
	if err := fs.MkdirAll(ctx, path.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		if err := fs.WriteFile(ctx, path.Join(dir, "a", fmt.Sprint(i)), make([]byte, i)); err != nil {
			t.Fatal(err)
		}
	}
	l := files.NewListings(fs)
	for i := range 50 {
		if info, err := l.Stat(ctx, path.Join(dir, "a", fmt.Sprint(i))); err != nil || info.Size != int64(i) {
			t.Fatalf("%d: %+v %v", i, info, err)
		}
	}
	if s, d := fs.stats.Load(), fs.lists.Load(); s != 3 || d != 1 {
		t.Errorf("50 files of a folder took %d stats and %d listings", s, d)
	}
	// A name the listing lacks is asked for: it may have come since.
	late := path.Join(dir, "a", "late")
	if _, err := l.Stat(ctx, late); !errors.Is(err, files.ErrNotExist) {
		t.Fatal(err)
	}
	if err := fs.WriteFile(ctx, late, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if info, err := l.Stat(ctx, late); err != nil || info.Size != 1 {
		t.Fatalf("%+v %v", info, err)
	}

	// Below a folder that is not there nothing is asked.
	before := fs.lists.Load()
	l.Prime(ctx, []string{path.Join(dir, "no", "deeper", "still"), path.Join(dir, "no"), path.Join(dir, "no", "deeper")}, 4, nil)
	if n := fs.lists.Load() - before; n != 1 {
		t.Errorf("%d listings for a missing tree", n)
	}
	if _, err := l.Dir(ctx, path.Join(dir, "no", "deeper")); !errors.Is(err, files.ErrNotExist) {
		t.Error(err)
	}

	// It follows what is made and removed.
	to := path.Join(dir, "no", "deeper", "Film.mp4")
	made, err := l.MissingDirs(ctx, path.Dir(to))
	if err != nil || !slices.Equal(made, []string{path.Join(dir, "no", "deeper"), path.Join(dir, "no")}) {
		t.Fatalf("%v %v", made, err)
	}
	l.Add(to)
	if made, err := l.MissingDirs(ctx, path.Dir(to)); err != nil || len(made) != 0 {
		t.Errorf("%v %v", made, err)
	}
	if err := l.Taken(ctx, path.Join(dir, "no", "deeper", "FILM.mp4"), ""); !errors.Is(err, files.ErrExist) {
		t.Errorf("a name differing in case: %v", err)
	}
	l.Drop(to)
	if err := l.Taken(ctx, to, ""); err != nil {
		t.Error(err)
	}
}
