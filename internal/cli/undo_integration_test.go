//go:build integration

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/shared/sshconn"
)

func TestUndoCommand(t *testing.T) {
	host := os.Getenv("APOGRAPH_RIG_SSH_HOST")
	if host == "" {
		t.Skip("APOGRAPH_RIG_SSH_HOST not set; run dev/reset.sh and dev/test.sh")
	}
	ctx := context.Background()
	port, _ := strconv.Atoi(os.Getenv("APOGRAPH_RIG_SSH_PORT"))
	key, kh, user := os.Getenv("APOGRAPH_RIG_SSH_KEY"), os.Getenv("APOGRAPH_RIG_SSH_KNOWN_HOSTS"), os.Getenv("APOGRAPH_RIG_SSH_USER")
	h, err := ssh.Dial(ctx, sshconn.Config{Host: host, Port: port, User: user, KeyFile: key, KnownHostsFile: kh})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	jdir := filepath.Join(dir, "journal")
	if err := os.WriteFile(cfg, fmt.Appendf(nil, "destination:\n  ssh: {host: %s, port: %d, user: %s, key: %s, known_hosts: %s}\njournal: %s\n",
		host, port, user, key, kh, jdir), 0o600); err != nil {
		t.Fatal(err)
	}

	root := os.Getenv("APOGRAPH_RIG_SSH_SCRATCH") + "/undo-cmd-" + strconv.Itoa(os.Getpid())
	defer func() { _, _ = h.Run(ctx, "rm", "-rf", root) }()
	from, to := root+"/in/it's here.mp4", root+"/videos/Studio/2020/it's here.mp4"
	if err := h.MkdirAll(ctx, root+"/in"); err != nil {
		t.Fatal(err)
	}
	if err := h.WriteFile(ctx, from, []byte("video")); err != nil {
		t.Fatal(err)
	}
	j, err := journal.Open(jdir, "test run")
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Move(ctx, "destination", h, from, to); err != nil {
		t.Fatal(err)
	}
	j.Abandon()

	out, err := run(t, "-c", cfg, "undo")
	if err != nil || !strings.Contains(out, "would move") || !strings.Contains(out, "dry run") {
		t.Fatalf("dry run: %s %v", out, err)
	}
	if _, err := h.Stat(ctx, to); err != nil {
		t.Fatalf("dry run changed something: %v", err)
	}
	if out, err := run(t, "-c", cfg, "undo", "--commit"); err != nil || !strings.Contains(out, "moved back") {
		t.Fatalf("commit: %s %v", out, err)
	}
	if _, err := h.Stat(ctx, from); err != nil {
		t.Fatalf("not restored: %v", err)
	}
	if _, err := h.Stat(ctx, root+"/videos"); !errors.Is(err, files.ErrNotExist) {
		t.Fatalf("created folders left: %v", err)
	}
	if out, err := run(t, "-c", cfg, "undo"); err != nil || !strings.Contains(out, "nothing to undo") {
		t.Fatalf("after: %s %v", out, err)
	}
}
