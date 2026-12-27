package steps

import (
	"context"
	"os"
	"path"
	"testing"
	"time"

	"github.com/Anastylosis/Apograph/internal/files"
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

// lateFS ends the context at a path, as a Ctrl-C or a timeout would.
type lateFS struct {
	local.FS
	at   string
	stop func()
}

func (f lateFS) Stat(ctx context.Context, p string) (files.Info, error) {
	if p == f.at {
		f.stop()
	}
	if err := ctx.Err(); err != nil {
		return files.Info{}, err
	}
	return f.FS.Stat(ctx, p)
}

func (f lateFS) ReadDir(ctx context.Context, p string) ([]files.Info, error) {
	if p == f.at {
		f.stop()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f.FS.ReadDir(ctx, p)
}

func TestLinksSubtitles(t *testing.T) {
	lib, jdir := fstest.TempDir(t), fstest.TempDir(t)
	root, videos := path.Join(lib, "performers"), path.Join(lib, "videos")
	put(t, path.Join(videos, "a.mp4"), video("a"))
	put(t, path.Join(videos, "a.en.srt"), "english")
	put(t, path.Join(videos, "a.vtt"), "plain")
	put(t, path.Join(videos, "a.txt"), "no subtitle")
	put(t, path.Join(videos, "bare"), video("b"))
	put(t, path.Join(videos, "bare.srt"), "for bare")
	gone := path.Join(videos, "gone.mp4")
	want := map[string]string{
		path.Join(root, "W", "S", "A.mp4"):         path.Join(videos, "a.mp4"),
		path.Join(root, "X", "S", "A.mp4"):         path.Join(videos, "a.mp4"),
		path.Join(root, "W", "S", "Vol. 1 (film)"): path.Join(videos, "bare"),
		path.Join(root, "W", "S", "Gone.mp4"):      gone,
		path.Join(root, "X", "S", "Gone.mp4"):      gone,
	}
	env := &Env{DstFS: local.FS{}}
	run := func(want map[string]string) LinkCounts {
		t.Helper()
		var err error
		if env.Journal, err = journal.Open(jdir, "test"); err != nil {
			t.Fatal(err)
		}
		c, err := Links(ctx, env, root, want)
		if err != nil {
			t.Fatal(err)
		}
		if err := env.Journal.Finish(); err != nil {
			t.Fatal(err)
		}
		return c
	}
	dry, err := Links(ctx, env, root, want)
	if err != nil {
		t.Fatal(err)
	}
	c := run(want)
	if c.Made != 8 || dry.Made != 8 || len(c.Unreadable) != 1 || c.Unreadable[0] != gone {
		t.Fatalf("%+v, dry run %+v", c, dry)
	}
	all := "W/S/A.en.srt|W/S/A.mp4|W/S/A.vtt|W/S/Vol. 1 (film)|W/S/Vol. 1 (film).srt|X/S/A.en.srt|X/S/A.mp4|X/S/A.vtt"
	if got := tree(t, root); got != ".links.manifest|"+all {
		t.Fatal(got)
	}
	if c := run(want); c.Kept != 8 || c.Made+c.Removed+c.Repointed != 0 {
		t.Fatalf("again %+v", c)
	}

	// A dry run cut anywhere says so, and never passes for a whole one.
	for _, at := range []string{root, videos, path.Join(root, "W", "S"), gone} {
		cutCtx, cancel := context.WithCancel(ctx)
		cut := &Env{DstFS: lateFS{at: at, stop: cancel}}
		if c, err := Links(cutCtx, cut, root, want); err == nil {
			t.Errorf("cut at %s: %+v", at, c)
		}
		cancel()
	}

	// A subtitle that went takes its links along; the video's stay.
	if err := os.Remove(path.Join(videos, "a.vtt")); err != nil {
		t.Fatal(err)
	}
	if c := run(want); c.Removed != 2 || c.Kept != 6 {
		t.Fatalf("%+v", c)
	}
	// Another case of a name is taken up in one go.
	if c := run(map[string]string{path.Join(root, "W", "S", "a.mp4"): path.Join(videos, "a.mp4")}); c.Made+c.Kept != 2 {
		t.Fatalf("%+v", c)
	}
	if got := tree(t, root); got != ".links.manifest|W/S/a.en.srt|W/S/a.mp4" {
		t.Fatal(got)
	}
}
