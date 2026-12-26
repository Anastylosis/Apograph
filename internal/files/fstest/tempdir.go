package fstest

import (
	"os"
	"path"
	"path/filepath"
	"testing"
)

// TempDir is t.TempDir as a host path. On Windows that means no drive letter:
// "/Users/x" is on the current drive, so the test moves there.
func TempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if v := filepath.VolumeName(dir); v != "" {
		t.Chdir(dir)
		dir = filepath.ToSlash(dir[len(v):])
	}
	return dir
}

// Present reports whether p is there, spelled exactly so: a Mac or Windows
// would answer for any case.
func Present(p string) bool {
	p = filepath.ToSlash(p)
	entries, _ := os.ReadDir(path.Dir(p))
	for _, e := range entries {
		if e.Name() == path.Base(p) {
			return true
		}
	}
	return false
}
