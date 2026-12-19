//go:build integration

package ssh

import (
	"context"
	"os"
	"strconv"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files/fstest"
)

// Runs against the rig's sshd; dev/test.sh sets the variables.
func TestConformance(t *testing.T) {
	host := os.Getenv("APOGRAPH_RIG_SSH_HOST")
	if host == "" {
		t.Skip("APOGRAPH_RIG_SSH_HOST not set; run dev/reset.sh and dev/test.sh")
	}
	port, _ := strconv.Atoi(os.Getenv("APOGRAPH_RIG_SSH_PORT"))
	h, err := Dial(context.Background(), Config{
		Host: host, Port: port, User: os.Getenv("APOGRAPH_RIG_SSH_USER"),
		KeyFile: os.Getenv("APOGRAPH_RIG_SSH_KEY"), KnownHostsFile: os.Getenv("APOGRAPH_RIG_SSH_KNOWN_HOSTS"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	root := os.Getenv("APOGRAPH_RIG_SSH_SCRATCH") + "/conformance-" + strconv.Itoa(os.Getpid())
	if err := h.MkdirAll(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	fstest.Run(t, h, root)
	if out, err := h.Run(context.Background(), "rsync", "--version"); err != nil || len(out) == 0 {
		t.Fatalf("rsync on the host: %v", err)
	}
}
