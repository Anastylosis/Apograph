package list

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Somebody edits the list just as an entry is added: neither is lost.
func TestAddWhileEdited(t *testing.T) {
	p := filepath.Join(t.TempDir(), "list.yaml")
	if err := os.WriteFile(p, []byte("- performer: Hester Prynne\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := writeFile(p, []byte("- performer: Hester Prynne\n- studio: Old\n"), func() error { return errMeanwhile })
	if !errors.Is(err, errMeanwhile) {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); strings.Contains(string(got), "Old") {
		t.Errorf("written all the same: %s", got)
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".list-*"))
	if len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}
