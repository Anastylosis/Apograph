package steps

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files/local"
	"github.com/Anastylosis/Apograph/internal/journal"
)

func TestLinks(t *testing.T) {
	lib, jdir := t.TempDir(), t.TempDir()
	root := filepath.Join(lib, "performers")
	a, b := filepath.Join(lib, "videos", "a.mp4"), filepath.Join(lib, "videos", "b.mp4")
	put(t, a, video("a"))
	put(t, b, video("b"))
	mine := filepath.Join(root, "W", "S", "a.mp4")
	theirs := filepath.Join(root, "W", "S", "taken.mp4")
	put(t, theirs, "someone else's file")
	want := map[string]string{mine: a, theirs: b}

	env := &Env{DstFS: local.FS{}}
	c, err := Links(ctx, env, root, want)
	if err != nil || c.Made != 1 || len(c.NotOurs) != 1 || present(mine) {
		t.Fatalf("dry run %+v %v", c, err)
	}
	run := func(want map[string]string) LinkCounts {
		t.Helper()
		j, err := journal.Open(jdir, "test")
		if err != nil {
			t.Fatal(err)
		}
		env.Journal = j
		c, err := Links(ctx, env, root, want)
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Finish(); err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := run(want); c.Made != 1 || len(c.NotOurs) != 1 {
		t.Fatalf("first %+v", c)
	}
	sa, _ := os.Stat(a)
	sm, _ := os.Stat(mine)
	if !os.SameFile(sa, sm) {
		t.Fatal("not a hard link")
	}
	if c := run(want); c.Kept != 1 || c.Made != 0 {
		t.Fatalf("second %+v", c)
	}
	// The scene's file changed: the link follows it.
	if c := run(map[string]string{mine: b}); c.Repointed != 1 {
		t.Fatalf("repoint %+v", c)
	}
	sb, _ := os.Stat(b)
	if sm, _ = os.Stat(mine); !os.SameFile(sb, sm) {
		t.Fatal("not re-pointed")
	}
	// Gone from the plan: the link and its emptied folders go; the other
	// file stays.
	if c := run(map[string]string{}); c.Removed != 1 {
		t.Fatalf("remove %+v", c)
	}
	if present(mine) || !present(theirs) || !present(a) {
		t.Fatal("removed the wrong things")
	}
	if c := run(map[string]string{}); c.Removed != 0 {
		t.Fatalf("again %+v", c)
	}
}
