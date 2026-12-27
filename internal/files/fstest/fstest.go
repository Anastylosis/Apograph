// Package fstest is the behaviour every files.FS must have, run against the
// local backend in unit tests and the SSH backend on the rig.
package fstest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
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

	t.Run("free", func(t *testing.T) {
		n, err := fs.FreeSpace(ctx, root)
		if err != nil || n <= 0 {
			t.Fatalf("free: %d %v", n, err)
		}
	})
}
