package journal

import (
	"context"
	"errors"
	"os"
	"path"
	"testing"
	"time"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/local"
)

var ctx = context.Background()

func put(t *testing.T, p, data string) {
	t.Helper()
	if err := os.MkdirAll(path.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func present(t *testing.T, p string) bool {
	t.Helper()
	return fstest.Present(p)
}

func TestFinishDeletes(t *testing.T) {
	dir, lib := fstest.TempDir(t), fstest.TempDir(t)
	put(t, path.Join(lib, "a.mp4"), "a")
	j, err := Open(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Move(ctx, "destination", local.FS{}, path.Join(lib, "a.mp4"), path.Join(lib, "S", "2020", "a.mp4")); err != nil {
		t.Fatal(err)
	}
	if err := j.Finish(); err != nil {
		t.Fatal(err)
	}
	if left, _ := Unfinished(dir); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	if !present(t, path.Join(lib, "S", "2020", "a.mp4")) {
		t.Fatal("move lost")
	}
}

func TestUndoInterruptedRun(t *testing.T) {
	dir, lib := fstest.TempDir(t), fstest.TempDir(t)
	fs := local.FS{}
	p := func(elem ...string) string { return path.Join(append([]string{lib}, elem...)...) }
	put(t, p("in", "a.mp4"), "aaa")
	put(t, p("in", "b.mp4"), "bb")
	put(t, p("in", "Case.mp4"), "c")
	put(t, p("videos", "keep.txt"), "already here")

	j, err := Open(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	steps := []error{
		j.Move(ctx, "destination", fs, p("in", "a.mp4"), p("videos", "S", "2020", "a.mp4")),
		j.Link(ctx, "destination", fs, p("videos", "S", "2020", "a.mp4"), p("performers", "P", "a.mp4")),
		j.Write(ctx, "destination", fs, p("videos", "S", "2020", "a.en.srt"), []byte("sub")),
		j.Move(ctx, "destination", fs, p("in", "Case.mp4"), p("in", "CASE.mp4")),
		// Interrupted between link and unlink.
		j.Do(Entry{Op: OpMove, Side: "destination", From: p("in", "b.mp4"), To: p("videos", "b.mp4")}, func() error {
			if err := fs.Link(ctx, p("in", "b.mp4"), p("videos", "b.mp4")); err != nil {
				return err
			}
			return errors.New("connection lost")
		}),
	}
	for i, err := range steps[:4] {
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	if steps[4] == nil {
		t.Fatal("the interrupted step reported success")
	}
	j.Abandon()

	if _, err := Open(dir, "next"); !errors.Is(err, ErrUnfinished) {
		t.Fatalf("a new run started over an unfinished one: %v", err)
	}
	left, _ := Unfinished(dir)

	planned, err := Undo(ctx, left[0], map[string]files.FS{"destination": fs}, true)
	if err != nil || len(planned) != 5 || !present(t, p("videos", "S", "2020", "a.mp4")) {
		t.Fatalf("dry run: %+v %v", planned, err)
	}

	if _, err := Undo(ctx, left[0], map[string]files.FS{"destination": fs}, false); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{p("in", "a.mp4"), p("in", "b.mp4"), p("in", "Case.mp4"), p("videos", "keep.txt")} {
		if !present(t, f) {
			t.Errorf("%s not restored", f)
		}
	}
	for _, f := range []string{p("videos", "S"), p("performers"), p("videos", "b.mp4"), p("in", "CASE.mp4")} {
		if present(t, f) {
			t.Errorf("%s still there", f)
		}
	}
	if left, _ := Unfinished(dir); len(left) != 0 {
		t.Fatalf("journal kept after undo: %v", left)
	}
	if j, err := Open(dir, "next"); err != nil {
		t.Fatal(err)
	} else {
		_ = j.Finish()
	}
}

func TestTornLastLine(t *testing.T) {
	dir, lib := fstest.TempDir(t), fstest.TempDir(t)
	put(t, path.Join(lib, "a"), "a")
	j, err := Open(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Move(ctx, "source", local.FS{}, path.Join(lib, "a"), path.Join(lib, "b")); err != nil {
		t.Fatal(err)
	}
	j.Abandon()
	f, _ := os.OpenFile(j.Path(), os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString(`{"seq":2,"op":"mo`)
	_ = f.Close()
	_, entries, err := Read(j.Path())
	if err != nil || len(entries) != 1 || !entries[0].Done {
		t.Fatalf("%+v %v", entries, err)
	}
}

func TestLock(t *testing.T) {
	dir := fstest.TempDir(t)
	j, err := Open(dir, "first")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, "second"); !errors.Is(err, ErrLocked) {
		t.Fatalf("second run: %v", err)
	}
	if err := j.Finish(); err != nil {
		t.Fatal(err)
	}
}

func TestUndoNeedsTheSide(t *testing.T) {
	dir, lib := fstest.TempDir(t), fstest.TempDir(t)
	put(t, path.Join(lib, "a"), "a")
	j, _ := Open(dir, "test")
	_ = j.Move(ctx, "source", local.FS{}, path.Join(lib, "a"), path.Join(lib, "b"))
	j.Abandon()
	if _, err := Undo(ctx, j.Path(), map[string]files.FS{}, false); err == nil {
		t.Fatal("undo without the source host succeeded")
	}
	if !present(t, j.Path()) {
		t.Fatal("journal deleted after a failed undo")
	}
}

func TestUndoCopy(t *testing.T) {
	dir, lib := fstest.TempDir(t), fstest.TempDir(t)
	staged := path.Join(lib, "incoming", "a.mp4")
	j, err := Open(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	seq, err := j.Begin(Entry{Op: OpCopy, Side: "destination", From: "/source/a.mp4", To: staged})
	if err != nil {
		t.Fatal(err)
	}
	put(t, staged, "partial")
	if _, err := j.Begin(Entry{Op: OpCopy, Side: "destination", To: path.Join(lib, "incoming", "never.mp4")}); err != nil {
		t.Fatal(err)
	}
	if err := j.Done(seq); err != nil {
		t.Fatal(err)
	}
	j.Abandon()
	steps, err := Undo(ctx, j.Path(), map[string]files.FS{"destination": local.FS{}}, false)
	if err != nil || len(steps) != 2 || present(t, staged) {
		t.Fatalf("%+v %v", steps, err)
	}
}

func TestOpenWaitsForTheLock(t *testing.T) {
	pollLock = 10 * time.Millisecond
	dir := fstest.TempDir(t)
	first, err := Open(dir, "first")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, "second"); !errors.Is(err, ErrLocked) {
		t.Fatalf("second Open: %v, want ErrLocked", err)
	}
	waited := make(chan struct{})
	got := make(chan error, 1)
	go func() {
		j, err := OpenWait(ctx, dir, "second", func() { close(waited) })
		if err == nil {
			err = j.Finish()
		}
		got <- err
	}()
	<-waited
	if err := first.Finish(); err != nil {
		t.Fatal(err)
	}
	if err := <-got; err != nil {
		t.Fatalf("OpenWait: %v", err)
	}

	held, err := Open(dir, "held")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Finish() }()
	c, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := OpenWait(c, dir, "gives up", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("OpenWait after the deadline: %v", err)
	}
}
