package ssh

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/journal"
)

func moves(t *testing.T, n int) (dir string, acts []files.Act) {
	t.Helper()
	dir = t.TempDir()
	for i := range n {
		from := filepath.Join(dir, "from", fmt.Sprintf("%03d.mp4", i))
		if err := os.MkdirAll(filepath.Dir(from), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(from, []byte(from), 0o644); err != nil {
			t.Fatal(err)
		}
		acts = append(acts, files.Act{Op: files.ActMove, From: from, To: filepath.Join(dir, "to", fmt.Sprintf("%03d.mp4", i))})
	}
	return dir, acts
}

// A script that arrives cut short, at any byte, does nothing at all.
func TestGroupScriptTorn(t *testing.T) {
	needsShell(t)
	dir, acts := moves(t, 2)
	// A quote in the name is where a torn line could still parse.
	acts[1].To = filepath.Join(dir, "to", "it's.mp4")
	script, err := groupScript(acts)
	if err != nil {
		t.Fatal(err)
	}
	whole := strings.LastIndex(script, "\nacts\n") + len("\nacts")
	for n := len(groupHelpers); n < whole; n++ {
		cmd := exec.Command("sh")
		cmd.Stdin = strings.NewReader(script[:n])
		_ = cmd.Run()
		if _, err := os.Stat(filepath.Join(dir, "to")); err == nil {
			t.Fatalf("the first %d of %d bytes moved something", n, len(script))
		}
	}
	if _, err := groupScript([]files.Act{{Op: files.ActRemove, From: "-rf"}}); err == nil {
		t.Error("a relative path was accepted")
	}
}

// Cut or cut off in the middle of a group, undo puts everything back.
func TestGroupCut(t *testing.T) {
	needsShell(t)
	for name, lose := range map[string]bool{"cancelled": false, "connection lost": true} {
		t.Run(name, func(t *testing.T) {
			s := serve(t, &testServer{})
			h := open(t, s.config(t, s.keys...))
			dir, acts := moves(t, 400)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				// Once the first are through.
				for !fstest.Present(acts[5].To) {
					if ctx.Err() != nil {
						return
					}
				}
				if lose {
					_ = s.conn.Load().Close()
				} else {
					cancel()
				}
			}()
			j, err := journal.Open(t.TempDir(), "test")
			if err != nil {
				t.Fatal(err)
			}
			errs := j.Group(ctx, "source", h, files.NewListings(h), acts)
			if err := errors.Join(errs...); err == nil {
				t.Skip("the group was through before the cut")
			} else if !errors.Is(err, files.ErrHalfDone) {
				t.Errorf("a cut group must keep the journal: %v", err)
			}
			j.Abandon()

			again := open(t, s.config(t, s.keys...))
			// The command may take a moment to notice.
			for range 3 {
				if _, err = journal.Undo(context.Background(), j.Path(), map[string]files.FS{"source": again}, false); err == nil {
					break
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range acts {
				if b, err := os.ReadFile(a.From); err != nil || string(b) != a.From {
					t.Fatalf("%s: %q %v", a.From, b, err)
				}
			}
			if fstest.Present(filepath.Join(dir, "to")) {
				t.Error("the folder the moves made is still there")
			}
		})
	}
}
