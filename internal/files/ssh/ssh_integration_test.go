//go:build integration

package ssh

import (
	"context"
	"os"
	"strconv"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/shared/sshconn"
)

// rig is the rig's source host; dev/test.sh sets the variables.
func rig(t *testing.T) *Host {
	t.Helper()
	host := os.Getenv("APOGRAPH_RIG_SSH_HOST")
	if host == "" {
		t.Skip("APOGRAPH_RIG_SSH_HOST not set; run dev/reset.sh and dev/test.sh")
	}
	port, _ := strconv.Atoi(os.Getenv("APOGRAPH_RIG_SSH_PORT"))
	return open(t, sshconn.Config{
		Host: host, Port: port, User: os.Getenv("APOGRAPH_RIG_SSH_USER"),
		KeyFile: os.Getenv("APOGRAPH_RIG_SSH_KEY"), KnownHostsFile: os.Getenv("APOGRAPH_RIG_SSH_KNOWN_HOSTS"),
	})
}

func TestConformance(t *testing.T) {
	h := rig(t)
	root := os.Getenv("APOGRAPH_RIG_SSH_SCRATCH") + "/conformance-" + strconv.Itoa(os.Getpid())
	if err := h.MkdirAll(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = h.Run(context.Background(), "rm", "-rf", root) }()
	fstest.Run(t, h, root)
	if out, err := h.Run(context.Background(), "rsync", "--version"); err != nil || len(out) == 0 {
		t.Fatalf("rsync on the host: %v", err)
	}
}

func TestCommands(t *testing.T) {
	h := rig(t)
	checkStream(t, h)
	checkCancelKills(t, h)
}
