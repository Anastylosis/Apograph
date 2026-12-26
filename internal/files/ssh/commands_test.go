package ssh

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// These run against the test's own server and against the rig's sshd.

func checkStream(t *testing.T, h *Host) {
	t.Helper()
	var lines []string
	err := h.Stream(context.Background(), strings.NewReader("b\na b\n"), func(l string) { lines = append(lines, l) }, "sort")
	if err != nil || strings.Join(lines, "|") != "a b|b" {
		t.Fatalf("%q %v", lines, err)
	}
	if err := h.Stream(context.Background(), nil, nil, "sh", "-c", "echo oops >&2; exit 3"); err == nil || !strings.Contains(err.Error(), "oops") {
		t.Fatalf("failure: %v", err)
	}
}

// checkCancelKills checks that a command whose context ends is killed on
// the host, by its pid. ps are more flags to list every process.
func checkCancelKills(t *testing.T, h *Host, ps ...string) {
	t.Helper()
	marker := "4242" + strconv.Itoa(os.Getpid())
	for name, run := range map[string]func(context.Context) error{
		"run": func(ctx context.Context) error { _, err := h.Run(ctx, "sleep", marker); return err },
		"stream": func(ctx context.Context) error {
			return h.Stream(ctx, strings.NewReader(""), nil, "sleep", marker)
		},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		err := run(ctx)
		cancel()
		if err == nil {
			t.Fatalf("%s: not cut", name)
		}
		time.Sleep(300 * time.Millisecond)
		out, _ := h.Run(context.Background(), "sh", "-c", "ps "+strings.Join(ps, " ")+" -o args | grep '^sleep "+marker+"' || true")
		if strings.TrimSpace(string(out)) != "" {
			t.Errorf("%s: still running on the host: %s", name, out)
		}
	}
	if out, err := h.Run(context.Background(), "echo", "still", "works"); err != nil || string(out) != "still works\n" {
		t.Fatalf("after the cuts: %q %v", out, err)
	}
}
