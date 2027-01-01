//go:build integration

package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
)

// Cove gives a file under 64 KiB no oshash, takes the one Apograph gives it,
// and keeps it through another scan.
func TestSmallFileOnRig(t *testing.T) {
	if os.Getenv("COVE_DST_URL") == "" {
		t.Skip("rig not set up; run dev/reset.sh and dev/test.sh")
	}
	ctx := context.Background()
	clip, err := exec.Command("docker", "compose", "-f", filepath.Join(rigDev, "docker-compose.yml"), "exec", "-T", "stash-src",
		"ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=160x120:rate=5:duration=2",
		"-c:v", "libx264", "-preset", "ultrafast", "-movflags", "frag_keyframe+empty_moov", "-f", "mp4", "pipe:1").Output()
	if err != nil || len(clip) == 0 || len(clip) >= 64<<10 {
		t.Fatalf("a clip of %d bytes: %v", len(clip), err)
	}
	dst := rigHost(t, "2202")
	resetDestination(t, dst)
	t.Cleanup(func() { resetDestination(t, dst) })
	const name = "/videos/small.mp4"
	if err := dst.WriteFile(ctx, "/srv/curated"+name, clip); err != nil {
		t.Fatal(err)
	}
	// Cove leaves files changed a moment ago for a later scan.
	if _, err := dst.Run(ctx, "touch", "-d", "2021-01-01", "/srv/curated"+name); err != nil {
		t.Fatal(err)
	}
	srv, h := rigDestination(t, "cove"), files.OshashBytes(clip)
	known := func() bool {
		t.Helper()
		if err := srv.Scan(ctx, []string{"/media" + name}); err != nil {
			t.Fatal(err)
		}
		found, err := srv.ScenesByOshash(ctx, []string{h})
		if err != nil {
			t.Fatal(err)
		}
		return len(found) == 1
	}
	if known() {
		t.Fatal("Cove hashes small files now: SetOshash has nothing left to do")
	}
	if err := srv.SetOshash(ctx, "/media"+name, h); err != nil {
		t.Fatal(err)
	}
	if !known() {
		t.Error("the oshash did not last")
	}
}
