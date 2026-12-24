package journal

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/local"
)

// A name already taken, by any case, is refused before anything is
// journaled, so undo never mistakes someone else's file for the run's.
func TestUndoLeavesTakenNames(t *testing.T) {
	dir := t.TempDir()
	fs := local.FS{}
	staged := filepath.Join(dir, "staging", "a.srt")
	mine := filepath.Join(dir, "lib", "a.srt")
	sameSize := filepath.Join(dir, "lib", "B.mp4")
	put(t, staged, "AAAA")
	put(t, mine, "the user's own subtitle")
	put(t, sameSize, "BBBB")
	put(t, filepath.Join(dir, "staging", "b.mp4"), "CCCC")

	j, err := Open(filepath.Join(dir, "j"), "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Move(ctx, "d", fs, staged, mine); !errors.Is(err, files.ErrExist) {
		t.Fatalf("move onto a taken name: %v", err)
	}
	if err := j.Move(ctx, "d", fs, filepath.Join(dir, "staging", "b.mp4"), filepath.Join(dir, "lib", "b.mp4")); !errors.Is(err, files.ErrExist) {
		t.Fatalf("move onto a name taken in another case: %v", err)
	}
	if err := j.Link(ctx, "d", fs, sameSize, mine); !errors.Is(err, files.ErrExist) {
		t.Fatalf("link onto a taken name: %v", err)
	}
	// A link that fails without changing anything is marked so.
	if err := j.Link(ctx, "d", fs, filepath.Join(dir, "missing"), filepath.Join(dir, "lib", "new.mp4")); err == nil {
		t.Fatal("link of a missing file")
	}
	j.Abandon()
	_, entries, err := Read(j.Path())
	if err != nil || len(entries) != 1 || !entries[0].Failed {
		t.Fatalf("journal: %+v %v", entries, err)
	}
	if _, err := Undo(ctx, j.Path(), map[string]files.FS{"d": fs}, false); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{mine: "the user's own subtitle", sameSize: "BBBB", staged: "AAAA"} {
		if b, err := os.ReadFile(p); err != nil || string(b) != want {
			t.Errorf("%s: %q %v", p, b, err)
		}
	}
}

// A change of case cut after its first link: undo removes the temporary
// name and leaves the file where it was.
func TestUndoCaseChangeCut(t *testing.T) {
	dir := t.TempDir()
	fs := local.FS{}
	from, to := filepath.Join(dir, "a.mp4"), filepath.Join(dir, "A.mp4")
	put(t, from, "x")
	if err := os.Link(from, files.CaseTemp(to)); err != nil {
		t.Fatal(err)
	}
	j, err := Open(filepath.Join(dir, "j"), "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Begin(Entry{Op: OpMove, Side: "d", From: from, To: to}); err != nil {
		t.Fatal(err)
	}
	j.Abandon()
	if _, err := Undo(ctx, j.Path(), map[string]files.FS{"d": fs}, false); err != nil {
		t.Fatal(err)
	}
	if !present(t, from) || present(t, files.CaseTemp(to)) {
		t.Fatal("temporary name left, or the file lost")
	}
}

// Undo stops at a step it cannot reverse: the copy a quarantined file
// rests on must not go when the file cannot come back.
func TestUndoStopsAtFailure(t *testing.T) {
	dir := t.TempDir()
	fs := local.FS{}
	staged, placed := filepath.Join(dir, "staging", "a.mp4"), filepath.Join(dir, "lib", "a.mp4")
	src, quarantined := filepath.Join(dir, "src", "a.mp4"), filepath.Join(dir, "q", "a.mp4")
	put(t, staged, "AAAA")
	put(t, src, "AAAA")
	j, err := Open(filepath.Join(dir, "j"), "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Move(ctx, "d", fs, staged, placed); err != nil {
		t.Fatal(err)
	}
	if err := j.Move(ctx, "s", fs, src, quarantined); err != nil {
		t.Fatal(err)
	}
	j.Abandon()
	if err := os.Remove(quarantined); err != nil {
		t.Fatal(err)
	}
	if _, err := Undo(ctx, j.Path(), map[string]files.FS{"d": fs, "s": fs}, false); err == nil {
		t.Fatal("undo succeeded")
	}
	if _, err := os.Stat(placed); err != nil {
		t.Fatalf("undo went past the failure and moved the copy: %v", err)
	}
}
