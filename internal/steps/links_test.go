package steps

import (
	"os"
	"path"
	"testing"
	"time"

	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/local"
	"github.com/Anastylosis/Apograph/internal/journal"
)

func TestLinks(t *testing.T) {
	lib, jdir := fstest.TempDir(t), fstest.TempDir(t)
	root := path.Join(lib, "performers")
	a, b := path.Join(lib, "videos", "a.mp4"), path.Join(lib, "videos", "b.mp4")
	put(t, a, video("a"))
	put(t, b, video("b"))
	mine := path.Join(root, "W", "S", "a.mp4")
	theirs := path.Join(root, "W", "S", "taken.mp4")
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
	// Same size: only the time tells the two files apart.
	if err := os.Chtimes(b, time.Unix(1e9, 0), time.Unix(1e9, 0)); err != nil {
		t.Fatal(err)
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
	// A hard link someone else made where a link would go is counted as
	// kept, but never taken over: dropped from the plan, it stays.
	if err := os.MkdirAll(path.Dir(mine), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(a, mine); err != nil {
		t.Fatal(err)
	}
	if c := run(map[string]string{mine: a}); c.Kept != 1 {
		t.Fatalf("theirs %+v", c)
	}
	if c := run(map[string]string{}); c.Removed != 0 || !present(mine) {
		t.Fatalf("removed a link it did not make: %+v", c)
	}
}

// Two new links whose folders differ only in case share one folder.
func TestLinksNewFolderCase(t *testing.T) {
	lib, jdir := fstest.TempDir(t), fstest.TempDir(t)
	root := path.Join(lib, "performers")
	a, b := path.Join(lib, "videos", "a.mp4"), path.Join(lib, "videos", "b.mp4")
	put(t, a, video("a"))
	put(t, b, video("b"))
	j, err := journal.Open(jdir, "test")
	if err != nil {
		t.Fatal(err)
	}
	env := &Env{DstFS: local.FS{}, Journal: j}
	want := map[string]string{
		path.Join(root, "Rig Woman", "S", "a.mp4"): a,
		path.Join(root, "rig woman", "s", "b.mp4"): b,
	}
	if c, err := Links(ctx, env, root, want); err != nil || c.Made != 2 {
		t.Fatalf("%+v %v", c, err)
	}
	if err := j.Finish(); err != nil {
		t.Fatal(err)
	}
	if present(path.Join(root, "rig woman")) || !present(path.Join(root, "Rig Woman", "S", "b.mp4")) {
		entries, _ := os.ReadDir(root)
		t.Fatalf("folders: %v", entries)
	}
}
