package files_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/local"
)

func TestSpelling(t *testing.T) {
	ctx := context.Background()
	lib := t.TempDir()
	if err := os.MkdirAll(filepath.Join(lib, "Example Studio", "2020"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(lib, "exact", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(lib, "EXACT"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := files.NewSpelling(local.FS{})
	for in, want := range map[string]string{
		lib + "/example studio/2020/a.mp4":   lib + "/Example Studio/2020/a.mp4",
		lib + "/EXAMPLE STUDIO/2021/b/c.mp4": lib + "/Example Studio/2021/b/c.mp4",
		lib + "/exact/X/f.mp4":               lib + "/exact/x/f.mp4",
		lib + "/New/a.mp4":                   lib + "/New/a.mp4",
		"/elsewhere/a.mp4":                   "/elsewhere/a.mp4",
	} {
		got, err := s.Resolve(ctx, lib, in)
		if err != nil || got != want {
			t.Errorf("%s: %s %v, want %s", in, got, err, want)
		}
	}
	if err := os.MkdirAll(filepath.Join(lib, "New"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.Forget(lib + "/New/a.mp4")
	if got, _ := s.Resolve(ctx, lib, lib+"/new/b.mp4"); got != lib+"/New/b.mp4" {
		t.Errorf("after Forget: %s", got)
	}
}
