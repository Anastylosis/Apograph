//go:build integration

package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	covego "github.com/Anastylosis/cove-go"
	stashgo "github.com/Anastylosis/stash-go"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/cove"
	"github.com/Anastylosis/Apograph/internal/server/stash"
	"github.com/Anastylosis/Apograph/internal/steps"
)

const (
	rigTwinSource = "/srv/catchall/Videos/Studio One/scene one.mp4"
	rigTwin       = "/srv/curated/videos/Rig Solo/2021/2021-05-06 - Rig Woman, Rig Other - Scene One [RS-101].mp4"
)

// reencoded is the rig's first scene at another quality.
func reencoded(t *testing.T) []byte {
	t.Helper()
	cmd := exec.Command("docker", "compose", "-f", filepath.Join(rigDev, "docker-compose.yml"), "exec", "-T", "stash-src",
		"ffmpeg", "-hide_banner", "-loglevel", "error", "-i", "/media/Videos/Studio One/scene one.mp4",
		"-c:v", "libx264", "-preset", "ultrafast", "-crf", "12", "-movflags", "frag_keyframe+empty_moov", "-f", "mp4", "pipe:1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	// Cove gives smaller files no oshash.
	if len(out) < 64<<10 {
		t.Fatalf("the re-encode has only %d bytes", len(out))
	}
	return out
}

func rigDestination(t *testing.T, kind string) server.Server {
	t.Helper()
	var srv server.Server
	var err error
	if kind == "stash" {
		srv, err = stash.Open(context.Background(), stash.Options{URL: os.Getenv("STASH_DST_URL"), APIKey: os.Getenv("STASH_DST_API_KEY")})
	} else {
		srv, err = cove.Open(context.Background(), cove.Options{URL: os.Getenv("COVE_DST_URL"), Username: os.Getenv("COVE_DST_USER"), Password: os.Getenv("COVE_DST_PASSWORD")})
	}
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func TestSameSceneOnRig(t *testing.T) {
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
	twin := reencoded(t)
	for _, kind := range []string{"stash", "cove"} {
		t.Run(kind, func(t *testing.T) {
			resetDestination(t, dst)
			t.Cleanup(func() {
				restoreSource(t, src)
				resetDestination(t, dst)
			})
			checkSameScene(t, kind, twin, src, dst)
		})
	}
}

// checkSameScene puts another encode of a source scene on the destination,
// then runs undecided, with each decision, and purges.
func checkSameScene(t *testing.T, kind string, twin []byte, src, dst *ssh.Host) {
	t.Helper()
	ctx := context.Background()
	if err := dst.MkdirAll(ctx, filepath.Dir(rigTwin)); err != nil {
		t.Fatal(err)
	}
	if err := dst.WriteFile(ctx, rigTwin, twin); err != nil {
		t.Fatal(err)
	}
	// Cove passes over a file changed a moment ago; a real copy keeps its
	// source's old time.
	if _, err := dst.Run(ctx, "touch", "-d", "2020-01-01 00:00:00", rigTwin); err != nil {
		t.Fatal(err)
	}
	srv := rigDestination(t, kind)
	if err := srv.Scan(ctx, []string{"/media/videos"}); err != nil {
		t.Fatal(err)
	}
	theirs := files.OshashBytes(twin)
	scenes, err := srv.ScenesByOshash(ctx, []string{theirs})
	if err != nil || scenes[theirs].ID == "" {
		t.Fatalf("the destination did not pick up the re-encode: %v %v", scenes, err)
	}
	// Another endpoint than the source's: only the id is the same.
	err = srv.UpdateScene(ctx, scenes[theirs].ID, server.SceneUpdate{Title: ptr("Scene One"),
		StashIDs: []server.StashID{{Endpoint: "https://mirror.rig.test/graphql", ID: rigIDs["scene"]}}})
	if err != nil {
		t.Fatal(err)
	}
	ours, err := files.Oshash(ctx, src, rigTwinSource)
	if err != nil {
		t.Fatal(err)
	}

	base, err := os.ReadFile(filepath.Join(rigDev, "apograph-"+kind+"-"+kind+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "apograph.yaml")
	decide := func(same string) {
		t.Helper()
		if err := os.WriteFile(cfg, []byte(string(base)+"\nsame_scene: "+same+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"-c", cfg, "run", "--move", "--no-list", "--no-generate", "--performer", "Rig Other"}
	untouched := func(when string) {
		t.Helper()
		if _, err := src.Stat(ctx, rigTwinSource); err != nil {
			t.Fatalf("%s: the source file went: %v", when, err)
		}
		if got := listing(t, dst, "/srv/curated/videos"); strings.Count(got, ".mp4") != 1 {
			t.Fatalf("%s: the destination has\n%s", when, got)
		}
	}

	decide("{mode: ask}")
	out, err := run(t, args...)
	if err != nil || !strings.Contains(out, "0 files to bring over") || !strings.Contains(out, "in another encode") ||
		!strings.Contains(out, ours) || !strings.Contains(out, theirs) || !strings.Contains(out, "240p, h264") {
		t.Fatalf("undecided dry run: %v\n%s", err, out)
	}
	if out, err := run(t, append(args, "--commit")...); err != nil {
		t.Fatalf("undecided run: %v\n%s", err, out)
	}
	untouched("undecided")

	decide(`{keep_both: ["` + ours + `"]}`)
	if out, err := run(t, args...); err != nil || !strings.Contains(out, "1 files to bring over") || !strings.Contains(out, "[RS-101] (2).mp4") {
		t.Fatalf("keep_both dry run: %v\n%s", err, out)
	}

	pair, _ := json.Marshal(map[string]string{ours: theirs})
	decide(`{keep_destination: ` + string(pair) + `}`)
	out, err = run(t, args...)
	if err != nil || !strings.Contains(out, "keeps another encode in its place") || !strings.Contains(out, "0 files to bring over") {
		t.Fatalf("keep_destination dry run: %v\n%s", err, out)
	}
	untouched("a dry run")
	if out, err := run(t, append(args, "--commit")...); err != nil || !strings.Contains(out, "quarantined 1") {
		t.Fatalf("keep_destination: %v\n%s", err, out)
	}
	if _, err := src.Stat(ctx, rigTwinSource); err == nil {
		t.Fatal("the source file was not quarantined")
	}

	// Purge goes by the kept file: age the day, then take that file away.
	today, old := rigQuarantine+"/"+time.Now().Format(steps.DayLayout), rigQuarantine+"/2000-01-01"
	if _, err := src.Run(ctx, "mv", today, old); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "-c", cfg, "quarantine", "purge"); err != nil || !strings.Contains(out, "delete "+old) || strings.Contains(out, "KEEP") {
		t.Fatalf("purge dry run: %v\n%s", err, out)
	}
	if err := dst.Remove(ctx, rigTwin); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "-c", cfg, "quarantine", "purge", "--commit"); err != nil || !strings.Contains(out, "deleted 0 files") {
		t.Fatalf("purge without the kept file: %v\n%s", err, out)
	}
}
