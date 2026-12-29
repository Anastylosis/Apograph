package cli

import (
	"context"
	"os"
	"path"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/local"
	"github.com/Anastylosis/Apograph/internal/journal"
)

func TestRunMarker(t *testing.T) {
	ctx := context.Background()
	p := path.Join(fstest.TempDir(t), "staging", markerName)
	open := func() *journal.Journal {
		t.Helper()
		j, err := journal.Open(fstest.TempDir(t), "test")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(j.Abandon)
		return j
	}
	j := open()
	if err := claimRun(ctx, local.FS{}, p, j, "run"); err != nil {
		t.Fatal(err)
	}
	if err := claimRun(ctx, local.FS{}, p, open(), "run"); err == nil {
		t.Fatal("claimed twice")
	}
	if err := j.Finish(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("finish left the marker")
	}

	// This machine's marker whose journal is gone is taken over; another
	// machine's is not.
	j = open()
	machine, err := machineID(path.Dir(j.Path()))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"host":"same","machine":"`+machine+`","journal":"/nonexistent/run.jsonl"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := claimRun(ctx, local.FS{}, p, j, "run"); err != nil {
		t.Fatalf("stale marker: %v", err)
	}
	j.Abandon()
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"host":"elsewhere","machine":"other","journal":"/nonexistent/run.jsonl","command":"sync"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := claimRun(ctx, local.FS{}, p, open(), "run"); err == nil || !strings.Contains(err.Error(), "elsewhere holds") {
		t.Fatalf("another machine's marker: %v", err)
	}
	if got := markerCheck(ctx, local.FS{}, p, false); !strings.Contains(got, "elsewhere holds") {
		t.Fatalf("doctor: %q", got)
	}
}
