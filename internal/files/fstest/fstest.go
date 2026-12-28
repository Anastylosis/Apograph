// Package fstest is the behaviour every files.FS must have, run against the
// local backend in unit tests and the SSH backend on the rig.
package fstest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"runtime"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
)

// Run checks fs inside root, an empty writable directory of that fs.
func Run(t *testing.T, fs files.FS, root string) {
	t.Helper()
	ctx := context.Background()
	p := func(elem ...string) string { return path.Join(append([]string{root}, elem...)...) }
	write := func(name string, data []byte) {
		t.Helper()
		if err := fs.MkdirAll(ctx, path.Dir(name)); err != nil {
			t.Fatal(err)
		}
		if err := fs.WriteFile(ctx, name, data); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("write-stat-read", func(t *testing.T) {
		write(p("a", "one.txt"), []byte("hello"))
		info, err := fs.Stat(ctx, p("a", "one.txt"))
		if err != nil || info.Size != 5 || info.IsDir || info.Name != "one.txt" {
			t.Fatalf("stat: %+v %v", info, err)
		}
		b, err := fs.ReadFile(ctx, p("a", "one.txt"))
		if err != nil || string(b) != "hello" {
			t.Fatalf("read: %q %v", b, err)
		}
		b, err = fs.ReadAt(ctx, p("a", "one.txt"), 1, 3)
		if err != nil || string(b) != "ell" {
			t.Fatalf("readat: %q %v", b, err)
		}
		if err := fs.WriteFile(ctx, p("a", "one.txt"), []byte("x")); !errors.Is(err, files.ErrExist) {
			t.Fatalf("overwrite: %v", err)
		}
	})

	t.Run("missing", func(t *testing.T) {
		if _, err := fs.Stat(ctx, p("nope")); !errors.Is(err, files.ErrNotExist) {
			t.Fatalf("stat: %v", err)
		}
		if _, err := fs.ReadDir(ctx, p("nope")); !errors.Is(err, files.ErrNotExist) {
			t.Fatalf("readdir: %v", err)
		}
	})

	t.Run("link-no-overwrite", func(t *testing.T) {
		write(p("l", "src"), []byte("s"))
		write(p("l", "taken"), []byte("t"))
		if err := fs.Link(ctx, p("l", "src"), p("l", "taken")); !errors.Is(err, files.ErrExist) {
			t.Fatalf("link over: %v", err)
		}
		if err := fs.Link(ctx, p("l", "src"), p("l", "new")); err != nil {
			t.Fatal(err)
		}
		dir, err := fs.ReadDir(ctx, p("l"))
		if err != nil || len(dir) != 3 {
			t.Fatalf("readdir: %+v %v", dir, err)
		}
	})

	t.Run("move", func(t *testing.T) {
		write(p("m", "from.mp4"), []byte("video"))
		write(p("m", "dst", "Other.mp4"), []byte("other"))
		if err := files.Move(ctx, fs, p("m", "from.mp4"), p("m", "dst", "other.MP4")); !errors.Is(err, files.ErrExist) {
			t.Fatalf("case collision: %v", err)
		}
		if err := files.Move(ctx, fs, p("m", "from.mp4"), p("m", "dst", "deep", "to.mp4")); err != nil {
			t.Fatal(err)
		}
		if _, err := fs.Stat(ctx, p("m", "from.mp4")); !errors.Is(err, files.ErrNotExist) {
			t.Fatalf("source left behind: %v", err)
		}
		if err := files.Move(ctx, fs, p("m", "dst", "deep", "to.mp4"), p("m", "dst", "deep", "TO.mp4")); err != nil {
			t.Fatalf("case-only rename: %v", err)
		}
		dir, _ := fs.ReadDir(ctx, p("m", "dst", "deep"))
		if len(dir) != 1 || dir[0].Name != "TO.mp4" {
			t.Fatalf("after case rename: %+v", dir)
		}
	})

	t.Run("oshash", func(t *testing.T) {
		for _, repeat := range []int{20000, 111} { // 111: 999 bytes
			data := bytes.Repeat([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9}, repeat)
			write(p("h", fmt.Sprintf("v%d.bin", repeat)), data)
			got, err := files.Oshash(ctx, fs, p("h", fmt.Sprintf("v%d.bin", repeat)))
			if err != nil || got != files.OshashBytes(data) {
				t.Fatalf("oshash %s %v, want %s", got, err, files.OshashBytes(data))
			}
		}
	})

	t.Run("group", func(t *testing.T) { group(t, fs, p("g")) })

	t.Run("free", func(t *testing.T) {
		n, err := fs.FreeSpace(ctx, root)
		if err != nil || n <= 0 {
			t.Fatalf("free: %d %v", n, err)
		}
	})
}

// group is what files.Group must do on fs, in dir.
func group(t *testing.T, fs files.FS, dir string) {
	ctx := context.Background()
	p := func(rel string) string { return path.Join(dir, rel) }
	if err := fs.MkdirAll(ctx, p("from")); err != nil {
		t.Fatal(err)
	}
	quoted := "it's $(a) `test` \"x\" & more.mp4"
	if runtime.GOOS == "windows" { // no " in its file names
		quoted = strings.ReplaceAll(quoted, `"`, "")
	}
	names := []string{"plain.mp4", quoted, "-dash and  spaces.mp4", "ünï – 日本.mp4", "linked.mp4", "old.mp4", "blocked.mp4"}
	for _, n := range append(names, "taken.mp4") {
		if err := fs.WriteFile(ctx, p("from/"+n), []byte(n)); err != nil {
			t.Fatal(err)
		}
	}
	var acts []files.Act
	for _, n := range names[:4] {
		acts = append(acts, files.Act{Op: files.ActMove, From: p("from/" + n), To: p("to/a b/" + n)})
	}
	data := "{\"kept\":\"it's %s \\\\n\"}\n"
	acts = append(acts,
		files.Act{Op: files.ActLink, From: p("from/linked.mp4"), To: p("to/linked.mp4")},
		files.Act{Op: files.ActWrite, To: p("to/new/note.json"), Data: []byte(data)},
		files.Act{Op: files.ActRemove, From: p("from/old.mp4")},
		// These fail, each by itself, and the one after still goes through.
		files.Act{Op: files.ActMove, From: p("from/taken.mp4"), To: p("to/linked.mp4")},
		files.Act{Op: files.ActWrite, To: p("to/linked.mp4"), Data: []byte("x")},
		files.Act{Op: files.ActMove, From: p("from/none.mp4"), To: p("to/none.mp4")},
		files.Act{Op: files.ActMove, From: p("from/blocked.mp4"), To: p("to/linked.mp4/x.mp4")},
		files.Act{Op: files.ActPrune, From: p("from")},
		files.Act{Op: files.ActMove, From: p("from/taken.mp4"), To: p("to/free.mp4")},
	)
	errs := files.Group(ctx, fs, acts)
	want := make([]error, len(acts))
	want[7], want[8], want[9], want[10], want[11] = files.ErrExist, files.ErrExist, files.ErrNotExist, files.ErrNotDone, files.ErrNotDone
	for i, err := range errs {
		if !errors.Is(err, want[i]) || (want[i] != nil && !errors.Is(err, files.ErrNotDone)) {
			t.Errorf("%s %s: %v, want %v", acts[i].Op, acts[i].From+acts[i].To, err, want[i])
		}
	}
	for _, n := range names[:4] {
		if b, err := fs.ReadFile(ctx, p("to/a b/"+n)); err != nil || string(b) != n {
			t.Errorf("%s: %q %v", n, b, err)
		}
	}
	for rel, want := range map[string]string{"to/linked.mp4": "linked.mp4", "from/linked.mp4": "linked.mp4", "to/new/note.json": data, "to/free.mp4": "taken.mp4", "from/blocked.mp4": "blocked.mp4"} {
		if b, err := fs.ReadFile(ctx, p(rel)); err != nil || string(b) != want {
			t.Errorf("%s: %q %v", rel, b, err)
		}
	}
	if left, _ := fs.ReadDir(ctx, p("from")); len(left) != 2 {
		t.Errorf("left behind: %+v", left)
	}
	if err := errors.Join(files.Group(ctx, fs, []files.Act{
		{Op: files.ActRemove, From: p("from/linked.mp4")}, {Op: files.ActRemove, From: p("from/blocked.mp4")}, {Op: files.ActPrune, From: p("from")},
	})...); err != nil {
		t.Error(err)
	}
	if _, err := fs.Stat(ctx, p("from")); !errors.Is(err, files.ErrNotExist) {
		t.Errorf("the empty folder stayed: %v", err)
	}
	if files.Group(ctx, fs, nil) != nil {
		t.Error("no acts, no errors")
	}
}
