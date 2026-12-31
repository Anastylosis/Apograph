//go:build integration

package journal

import (
	"errors"
	"os"
	"path"
	"strconv"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/shared/sshconn"
)

func TestUndoOverSSH(t *testing.T) {
	host := os.Getenv("APOGRAPH_RIG_SSH_HOST")
	if host == "" {
		t.Skip("APOGRAPH_RIG_SSH_HOST not set; run dev/reset.sh and dev/test.sh")
	}
	port, _ := strconv.Atoi(os.Getenv("APOGRAPH_RIG_SSH_PORT"))
	h, err := ssh.Dial(ctx, sshconn.Config{
		Host: host, Port: port, User: os.Getenv("APOGRAPH_RIG_SSH_USER"),
		KeyFile: os.Getenv("APOGRAPH_RIG_SSH_KEY"), KnownHostsFile: os.Getenv("APOGRAPH_RIG_SSH_KNOWN_HOSTS"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	root := os.Getenv("APOGRAPH_RIG_SSH_SCRATCH") + "/journal-" + strconv.Itoa(os.Getpid())
	p := func(elem ...string) string { return path.Join(append([]string{root}, elem...)...) }
	defer func() { _, _ = h.Run(ctx, "rm", "-rf", root) }()
	for _, f := range []string{"a.mp4", "b.mp4"} {
		if err := h.MkdirAll(ctx, p("in")); err != nil {
			t.Fatal(err)
		}
		if err := h.WriteFile(ctx, p("in", f), []byte(f)); err != nil {
			t.Fatal(err)
		}
	}

	j, err := Open(t.TempDir(), "rig")
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Move(ctx, "destination", h, p("in", "a.mp4"), p("videos", "S", "a.mp4")); err != nil {
		t.Fatal(err)
	}
	if err := j.Link(ctx, "destination", h, p("videos", "S", "a.mp4"), p("performers", "P", "a.mp4")); err != nil {
		t.Fatal(err)
	}
	_ = j.Do(Entry{Op: OpMove, Side: "destination", From: p("in", "b.mp4"), To: p("videos", "b.mp4")}, func() error {
		if err := h.MkdirAll(ctx, p("videos")); err != nil {
			return err
		}
		if err := h.Link(ctx, p("in", "b.mp4"), p("videos", "b.mp4")); err != nil {
			return err
		}
		return errors.New("interrupted")
	})
	j.Abandon()

	if _, err := Undo(ctx, j.Path(), map[string]files.FS{"destination": h}, false); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{p("in", "a.mp4"), p("in", "b.mp4")} {
		if _, err := h.Stat(ctx, f); err != nil {
			t.Errorf("%s not restored: %v", f, err)
		}
	}
	for _, f := range []string{p("videos", "S"), p("videos", "b.mp4"), p("performers")} {
		if _, err := h.Stat(ctx, f); !errors.Is(err, files.ErrNotExist) {
			t.Errorf("%s still there: %v", f, err)
		}
	}
}
