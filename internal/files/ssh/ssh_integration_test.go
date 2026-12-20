//go:build integration

package ssh

import (
	"context"
	"os"
	"strconv"
	"strings"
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
	defer func() { _, _ = h.Run(context.Background(), "rm", "-rf", root) }()
	fstest.Run(t, h, root)
	if out, err := h.Run(context.Background(), "rsync", "--version"); err != nil || len(out) == 0 {
		t.Fatalf("rsync on the host: %v", err)
	}
}

func TestStream(t *testing.T) {
	host := os.Getenv("APOGRAPH_RIG_SSH_HOST")
	if host == "" {
		t.Skip("APOGRAPH_RIG_SSH_HOST not set")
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
	var lines []string
	err = h.Stream(context.Background(), strings.NewReader("b\na b\n"), func(l string) { lines = append(lines, l) }, "sort")
	if err != nil || strings.Join(lines, "|") != "a b|b" {
		t.Fatalf("%q %v", lines, err)
	}
	if err := h.Stream(context.Background(), nil, nil, "sh", "-c", "echo oops >&2; exit 3"); err == nil || !strings.Contains(err.Error(), "oops") {
		t.Fatalf("failure: %v", err)
	}
}
