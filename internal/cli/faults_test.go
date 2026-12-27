package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/memserver"
)

// contents counts the videos anywhere in the world by their checksum.
func (w *world) contents() map[[32]byte]int {
	w.t.Helper()
	out := map[[32]byte]int{}
	for f := range strings.SplitSeq(w.tree(""), "\n") {
		if path.Ext(f) != ".mp4" {
			continue
		}
		data, err := os.ReadFile(path.Join(w.dir, f))
		if err != nil {
			w.t.Fatal(err)
		}
		out[sha256.Sum256(data)]++
	}
	return out
}

var errDisk = errors.New("input/output error")

// TestEveryFault fails each file operation of a run that moves files and
// replaces an encode, once as a single failed operation and once as a lost
// connection. Whatever fails, no file's contents may be lost, undo must
// work, and the next run must bring everything over.
func TestEveryFault(t *testing.T) {
	for name, lost := range map[string]bool{"one failure": false, "lost connection": true} {
		t.Run(name, func(t *testing.T) {
			n := 1
			for faultAt(t, n, lost) {
				n += faultStep
			}
			if n < 100 {
				t.Errorf("the run has only %d operations", n)
			}
		})
	}
}

// faultAt reports whether the run got as far as operation n.
func faultAt(t *testing.T, n int, lost bool) bool {
	t.Helper()
	w, srcHash, _ := newTwins(t)
	w.set("mode: move\n", "mode: move\nsame_scene: {mode: ask, keep_source: ["+srcHash+"]}\ncopy: {streams: 1}\n")
	had := w.contents()

	var ops atomic.Int64
	fault := func() error {
		if op := int(ops.Add(1)); op < n || (!lost && op > n) {
			return nil
		}
		if lost {
			return ssh.ErrDown
		}
		return errDisk
	}
	w.srcH.before, w.dstH.before = fault, fault
	var out bytes.Buffer
	runErr := w.start(context.Background(), &out, runAda...)
	if int(ops.Load()) < n {
		return false
	}
	w.srcH.before, w.dstH.before = nil, nil

	w.kept(n, "after the run", had, out.String())
	if err := w.start(context.Background(), &out, "undo", "--commit"); err != nil {
		t.Fatalf("operation %d failed (%v): undo: %v\n%s", n, runErr, err, &out)
	}
	w.kept(n, "after undo", had, out.String())
	if err := w.start(context.Background(), &out, runAda...); err != nil {
		t.Fatalf("operation %d failed (%v): the next run: %v\n%s", n, runErr, err, &out)
	}
	w.kept(n, "after the next run", had, out.String())
	if strings.Contains(w.tree("curated"), "One (2).mp4") {
		// Cut before the server forgot the replaced file, whose name the
		// new one waits for. The run says what settles it.
		w.clean(w.dst, "curated")
		if err := w.start(context.Background(), &out, "replan", "--performer", "Ada", "--commit"); err != nil {
			t.Fatalf("operation %d failed (%v): replan: %v\n%s", n, runErr, err, &out)
		}
		w.kept(n, "after the replan", had, out.String())
	}
	library := "\n" + w.tree("curated") + "\n"
	for _, f := range []string{placedOne, placedTwo, placedThree} {
		if !strings.Contains(library, "\n"+f+"\n") {
			t.Errorf("operation %d failed (%v): the library lacks %s:%s\n%s", n, runErr, f, library, &out)
		}
	}
	return !t.Failed()
}

// clean is a server's clean: it forgets the files no longer on disk.
func (w *world) clean(s *memserver.Server, dir string) {
	w.t.Helper()
	var gone []server.File
	for _, sc := range s.Scenes() {
		for _, f := range sc.Files {
			if !fstest.Present(path.Join(w.dir, dir) + strings.TrimPrefix(f.Path, "/media")) {
				gone = append(gone, f)
			}
		}
	}
	if err := s.ForgetFiles(context.Background(), gone); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) kept(n int, when string, had map[[32]byte]int, out string) {
	w.t.Helper()
	have := w.contents()
	for hash := range had {
		if have[hash] == 0 {
			w.t.Fatalf("operation %d: %s, %x is gone:\n%s\n%s", n, when, hash, w.tree(""), out)
		}
	}
}
