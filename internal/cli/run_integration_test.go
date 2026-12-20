//go:build integration

package cli

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	covego "github.com/Anastylosis/cove-go"
	stashgo "github.com/Anastylosis/stash-go"

	"github.com/Anastylosis/Apograph/internal/files/ssh"
)

const rigDev = "../../dev"

func rigHost(t *testing.T, port string) *ssh.Host {
	t.Helper()
	p, _ := strconv.Atoi(port)
	h, err := ssh.Dial(context.Background(), ssh.Config{
		Host: os.Getenv("APOGRAPH_RIG_SSH_HOST"), Port: p, User: os.Getenv("APOGRAPH_RIG_SSH_USER"),
		KeyFile: os.Getenv("APOGRAPH_RIG_SSH_KEY"), KnownHostsFile: os.Getenv("APOGRAPH_RIG_SSH_KNOWN_HOSTS"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

// resetDestination empties the destination library and has both
// destination servers forget what they had.
func resetDestination(t *testing.T, dst *ssh.Host) {
	t.Helper()
	ctx := context.Background()
	if _, err := dst.Run(ctx, "sh", "-c", "rm -rf /srv/curated/videos/* /srv/curated/incoming/*"); err != nil {
		t.Fatal(err)
	}
	sc := stashgo.NewClient(os.Getenv("STASH_DST_URL"), stashgo.WithAPIKey(os.Getenv("STASH_DST_API_KEY")))
	id, err := sc.MetadataClean(ctx, stashgo.CleanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for {
		job, found, err := sc.FindJob(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !found || job.Status == stashgo.JobFinished || job.Status == stashgo.JobFailed || job.Status == stashgo.JobCancelled {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	cc := covego.NewClient(os.Getenv("COVE_DST_URL"), covego.WithLogin(os.Getenv("COVE_DST_USER"), os.Getenv("COVE_DST_PASSWORD")))
	cid, err := cc.StartClean(ctx, covego.CleanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cc.WaitJob(ctx, cid, 500*time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

func destinationPaths(t *testing.T, kind string) []string {
	t.Helper()
	ctx := context.Background()
	var paths []string
	switch kind {
	case "stash":
		sc := stashgo.NewClient(os.Getenv("STASH_DST_URL"), stashgo.WithAPIKey(os.Getenv("STASH_DST_API_KEY")))
		scenes, _, err := sc.FindScenesSelecting(ctx, stashgo.SceneFilter{}, "files { path }", 1, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range scenes {
			for _, f := range s.Files {
				paths = append(paths, f.Path)
			}
		}
	case "cove":
		cc := covego.NewClient(os.Getenv("COVE_DST_URL"), covego.WithLogin(os.Getenv("COVE_DST_USER"), os.Getenv("COVE_DST_PASSWORD")))
		vs, err := cc.FindAllVideos(ctx, covego.VideoFilter{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range vs {
			for _, f := range v.Files {
				paths = append(paths, f.Path)
			}
		}
	}
	sort.Strings(paths)
	return paths
}

func TestRunOnMixedPairs(t *testing.T) {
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
	dst := rigHost(t, "2202")
	resetDestination(t, dst)
	t.Cleanup(func() { resetDestination(t, dst) })

	var want []string
	for p := range rigWant {
		want = append(want, "/media/videos/"+p)
	}
	sort.Strings(want)

	for _, pair := range [][2]string{{"stash", "cove"}, {"cove", "stash"}} {
		cfg := filepath.Join(rigDev, "apograph-"+pair[0]+"-"+pair[1]+".yaml")
		args := []string{"-c", cfg, "run", "--performer", "Rig Woman", "--studio", "Rig Network"}
		if out, err := run(t, args...); err != nil || !strings.Contains(out, "6 files to bring over") {
			t.Fatalf("%v dry run: %v\n%s", pair, err, out)
		}
		if got := destinationPaths(t, pair[1]); len(got) != 0 {
			t.Fatalf("%v: the dry run changed the destination: %v", pair, got)
		}
		if out, err := run(t, append(args, "--commit")...); err != nil || !strings.Contains(out, "placed 6 files") {
			t.Fatalf("%v: %v\n%s", pair, err, out)
		}
		if got := destinationPaths(t, pair[1]); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%v: destination has\n%s\nwant\n%s", pair, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if out, err := run(t, args...); err != nil || !strings.Contains(out, "0 files to bring over") || !strings.Contains(out, "6 already on the destination") {
			t.Fatalf("%v rerun: %v\n%s", pair, err, out)
		}
		if out, err := dst.Run(ctx, "find", "/srv/curated/incoming", "-type", "f"); err != nil || len(out) != 0 {
			t.Fatalf("%v: staging not emptied: %s %v", pair, out, err)
		}
		resetDestination(t, dst)
	}
}
