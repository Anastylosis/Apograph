//go:build integration

package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	covego "github.com/Anastylosis/cove-go"
	stashgo "github.com/Anastylosis/stash-go"

	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/steps"
)

const rigQuarantine = "/srv/catchall/.apograph-quarantine"

// cutWriter cancels a command once its output says on.
type cutWriter struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	on     string
	cancel func()
}

func (w *cutWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	if strings.Contains(w.buf.String(), w.on) {
		w.cancel()
	}
	return len(p), nil
}

// runCut runs the command and cuts it, as Ctrl-C would, once its output
// says on.
func runCut(t *testing.T, on string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := NewRootCmd("test", "", "")
	w := &cutWriter{on: on, cancel: cancel}
	cmd.SetOut(w)
	cmd.SetErr(w)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	return w.buf.String(), err
}

func listing(t *testing.T, h *ssh.Host, dir string) string {
	t.Helper()
	out, err := h.Run(context.Background(), "sh", "-c", "cd \"$1\" 2>/dev/null && find . -type f | sort", "sh", dir)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// restoreSource moves whatever a failed test left in the quarantine back.
func restoreSource(t *testing.T, src *ssh.Host) {
	t.Helper()
	script := `cd "$1" 2>/dev/null || exit 0
for day in */; do
	(cd "$day" && find . -type f | while read -r f; do mkdir -p "/$(dirname "${f#./}")"; mv -n "$f" "/${f#./}"; done)
done
rm -rf "$1"/* `
	if _, err := src.Run(context.Background(), "sh", "-c", script, "sh", rigQuarantine); err != nil {
		t.Error(err)
	}
}

func TestMoveOnRig(t *testing.T) {
	if os.Getenv("STASH_DST_URL") == "" || os.Getenv("COVE_DST_URL") == "" {
		t.Skip("rig not set up; run dev/reset.sh and dev/test.sh")
	}
	ctx := context.Background()
	if err := seedStash(ctx, stashgo.NewClient(os.Getenv("STASH_SRC_URL"), stashgo.WithAPIKey(os.Getenv("STASH_SRC_API_KEY")))); err != nil {
		t.Fatal(err)
	}
	if err := seedCove(ctx, covego.NewClient(os.Getenv("COVE_SRC_URL"),
		covego.WithLogin(os.Getenv("COVE_SRC_USER"), os.Getenv("COVE_SRC_PASSWORD")))); err != nil {
		t.Fatal(err)
	}
	src, dst := rigHost(t, "2201"), rigHost(t, "2202")
	for _, pair := range [][2]string{{"stash", "stash"}, {"stash", "cove"}, {"cove", "stash"}, {"cove", "cove"}} {
		t.Run(pair[0]+"-"+pair[1], func(t *testing.T) {
			resetDestination(t, dst)
			t.Cleanup(func() {
				restoreSource(t, src)
				resetDestination(t, dst)
			})
			checkMove(t, filepath.Join(rigDev, "apograph-"+pair[0]+"-"+pair[1]+".yaml"), src, dst)
		})
	}
}

// checkMove cuts a move run, undoes it, runs it again to the end, purges an
// old day and restores today's.
func checkMove(t *testing.T, cfg string, src, dst *ssh.Host) {
	t.Helper()
	before := listing(t, src, "/srv/catchall/Videos")
	args := []string{"-c", cfg, "run", "--move", "--no-list", "--performer", "Rig Woman", "--studio", "Rig Network"}

	// Cut after placing and renaming: undo reverses all of it.
	out, err := runCut(t, "generate: ", append(args, "--commit")...)
	if err == nil || !strings.Contains(err.Error(), "cut off") {
		t.Fatalf("not cut: %v\n%s", err, out)
	}
	if out, err := run(t, "-c", cfg, "undo", "--commit"); err != nil {
		t.Fatalf("undo: %v\n%s", err, out)
	}
	if got := listing(t, src, "/srv/catchall/Videos"); got != before {
		t.Fatalf("after undo the source has\n%s\nwant\n%s", got, before)
	}
	if got := listing(t, dst, "/srv/curated/videos"); got != "" {
		t.Fatalf("after undo the library has\n%s", got)
	}

	// The re-run places what undo left in staging.
	out, err = run(t, args...)
	if err != nil || !strings.Contains(out, "6 files to bring over (0 B to copy)") || !strings.Contains(out, "the 6 new files follow once copied and verified") {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	// Cut while verifying: what was placed stands, nothing is quarantined,
	// and there is nothing to undo.
	out, err = runCut(t, "verify: ", append(args, "--commit")...)
	if err == nil || !strings.Contains(err.Error(), "nothing was quarantined") {
		t.Fatalf("not cut while verifying: %v\n%s", err, out)
	}
	if out, err := run(t, "-c", cfg, "undo"); err != nil || !strings.Contains(out, "nothing to undo") {
		t.Fatalf("after a verify cut: %v\n%s", err, out)
	}
	if got := listing(t, src, "/srv/catchall/Videos"); got != before {
		t.Fatalf("a verify cut changed the source:\n%s", got)
	}
	// The next run verifies the six it finds on the destination and
	// quarantines them.
	out, err = run(t, append(args, "--commit")...)
	if err != nil || !strings.Contains(out, "placed 0 files") || !strings.Contains(out, "verified 6 of 6 files; quarantined 6") ||
		!strings.Contains(out, "run a clean on the source server") {
		t.Fatalf("move: %v\n%s", err, out)
	}
	day := time.Now().Format(steps.DayLayout)
	moved := listing(t, src, rigQuarantine+"/"+day)
	sidecar := strings.Contains(moved, "scene one.en.srt")
	if strings.Count(moved, ".mp4")+strings.Count(moved, ".mkv") != 6 || sidecar != strings.Contains(cfg, "-stash.yaml") {
		t.Fatalf("quarantine holds\n%s", moved)
	}
	if out, err := run(t, "-c", cfg, "quarantine"); err != nil || !strings.Contains(out, day) || strings.Contains(out, "purge deletes it") {
		t.Fatalf("quarantine: %v\n%s", err, out)
	}
	if out, err := run(t, args...); err != nil || !strings.Contains(out, "0 files to bring over") || !strings.Contains(out, "0 already on the destination") {
		t.Fatalf("after the move: %v\n%s", err, out)
	}

	checkPurge(t, cfg, src, dst)

	if out, err := run(t, "-c", cfg, "quarantine", "restore", day); err != nil || !strings.Contains(out, "files would go back") {
		t.Fatalf("restore dry run: %v\n%s", err, out)
	}
	if out, err := run(t, "-c", cfg, "quarantine", "restore", day, "--commit"); err != nil || !strings.Contains(out, "files back on the source") {
		t.Fatalf("restore: %v\n%s", err, out)
	}
	if got := listing(t, src, "/srv/catchall/Videos"); got != before {
		t.Fatalf("after restore the source has\n%s\nwant\n%s", got, before)
	}
}

// checkPurge plants an old quarantine day holding one file the destination
// has and one it lacks: purge deletes the first only, and leaves today's.
func checkPurge(t *testing.T, cfg string, src, dst *ssh.Host) {
	t.Helper()
	ctx := context.Background()
	old := rigQuarantine + "/2000-01-01/srv/catchall/Videos/old"
	have, err := dst.ReadFile(ctx, "/srv/curated/videos/Rig Solo/2021/2021-05-06 - Rig Woman, Rig Other - Scene One [RS-101].mp4")
	if err != nil {
		t.Fatal(err)
	}
	lacks := bytes.Repeat([]byte("not on the destination "), 4096)
	if err := src.MkdirAll(ctx, old); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"gone.mp4": have, "kept.mp4": lacks} {
		if err := src.WriteFile(ctx, old+"/"+name, data); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _, _ = src.Run(ctx, "rm", "-rf", rigQuarantine+"/2000-01-01") })
	out, err := run(t, "-c", cfg, "quarantine", "purge")
	if err != nil || !strings.Contains(out, "delete "+old+"/gone.mp4") || !strings.Contains(out, "KEEP   "+old+"/kept.mp4") ||
		!strings.Contains(out, "1 files") || strings.Contains(out, time.Now().Format(steps.DayLayout)) {
		t.Fatalf("purge dry run: %v\n%s", err, out)
	}
	if out, err := run(t, "-c", cfg, "quarantine", "purge", "--commit"); err != nil || !strings.Contains(out, "deleted 1 files") {
		t.Fatalf("purge: %v\n%s", err, out)
	}
	if _, err := src.Stat(ctx, old+"/gone.mp4"); err == nil {
		t.Error("purge kept the verified file")
	}
	if _, err := src.Stat(ctx, old+"/kept.mp4"); err != nil {
		t.Errorf("purge deleted the file the destination lacks: %v", err)
	}
}
