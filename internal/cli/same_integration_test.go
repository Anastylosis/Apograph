//go:build integration

package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// rigSource is the source server, whose scene gets the phash the rig's
// scans do not make.
func rigSource(t *testing.T, kind string) server.Server {
	t.Helper()
	var srv server.Server
	var err error
	if kind == "stash" {
		srv, err = stash.Open(context.Background(), stash.Options{URL: os.Getenv("STASH_SRC_URL"), APIKey: os.Getenv("STASH_SRC_API_KEY")})
	} else {
		srv, err = cove.Open(context.Background(), cove.Options{URL: os.Getenv("COVE_SRC_URL"), Username: os.Getenv("COVE_SRC_USER"), Password: os.Getenv("COVE_SRC_PASSWORD")})
	}
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func setPhash(t *testing.T, srv server.Server, oshash, phash string) {
	t.Helper()
	found, err := srv.ScenesByOshash(context.Background(), []string{oshash})
	if err != nil || len(found[oshash].Files) == 0 {
		t.Fatalf("%v %v", found, err)
	}
	for _, f := range found[oshash].Files {
		if f.Oshash == oshash {
			if err := srv.SetPhash(context.Background(), f.ID, phash); err != nil {
				t.Fatal(err)
			}
		}
	}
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
		// The old file under the name the new one gets, and under another.
		for name, old := range map[string]string{"same-name": rigTwin, "other-name": "/srv/curated/videos/Rig Solo/2021/older name.mp4"} {
			t.Run(kind+"-replace-"+name, func(t *testing.T) {
				resetDestination(t, dst)
				t.Cleanup(func() {
					restoreSource(t, src)
					_, _ = dst.Run(context.Background(), "rm", "-rf", rigReplaced)
					resetDestination(t, dst)
				})
				checkReplace(t, kind, old, twin, src, dst)
			})
		}
	}
}

const rigReplaced = "/srv/curated/.apograph-replaced"

// plantTwin puts the re-encode at p on the destination, as a scene curated
// there, and gives both files one phash. It returns the scene's id.
func plantTwin(t *testing.T, srv server.Server, kind, p, title string, twin []byte, dst *ssh.Host, ours string) string {
	t.Helper()
	ctx := context.Background()
	if err := dst.MkdirAll(ctx, filepath.Dir(p)); err != nil {
		t.Fatal(err)
	}
	if err := dst.WriteFile(ctx, p, twin); err != nil {
		t.Fatal(err)
	}
	// Cove passes over a file changed a moment ago; a real copy keeps its
	// source's old time.
	if _, err := dst.Run(ctx, "touch", "-d", "2019-01-01 00:00:00", p); err != nil {
		t.Fatal(err)
	}
	if err := srv.Scan(ctx, []string{"/media/videos"}); err != nil {
		t.Fatal(err)
	}
	theirs := files.OshashBytes(twin)
	scenes, err := srv.ScenesByOshash(ctx, []string{theirs})
	if err != nil || scenes[theirs].ID == "" {
		t.Fatalf("the destination did not pick up the re-encode: %v %v", scenes, err)
	}
	studio, err := srv.EnsureStudio(ctx, "Rig Solo", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := srv.EnsurePerformer(ctx, "Rig Other", "NON_BINARY", nil)
	if err != nil {
		t.Fatal(err)
	}
	woman, err := srv.EnsurePerformer(ctx, "Rig Woman", "FEMALE", nil)
	if err != nil {
		t.Fatal(err)
	}
	err = srv.UpdateScene(ctx, scenes[theirs].ID, server.SceneUpdate{Title: ptr(title), Details: ptr("curated by hand"), Date: ptr("2021-05-06"), Code: ptr("RS-101"),
		StudioID: &studio, PerformerIDs: []string{other, woman},
		StashIDs: []server.StashID{{Endpoint: "https://mirror.rig.test/graphql", ID: rigIDs["scene"]}}})
	if err != nil {
		t.Fatal(err)
	}
	setPhash(t, srv, theirs, "ff00ff00ff00ff01")
	setPhash(t, rigSource(t, kind), ours, "ff00ff00ff00ff00")
	return scenes[theirs].ID
}

// checkReplace has a better source file replace the destination's: first
// cut and undone, then to the end.
func checkReplace(t *testing.T, kind, old string, twin []byte, src, dst *ssh.Host) {
	t.Helper()
	ctx := context.Background()
	ours, err := files.Oshash(ctx, src, rigTwinSource)
	if err != nil {
		t.Fatal(err)
	}
	theirs := files.OshashBytes(twin)
	srv := rigDestination(t, kind)
	// Curated under the old file's own name, the new one must end up with it.
	title := "Curated Title"
	if old == rigTwin {
		title = "Scene One"
	}
	scene := plantTwin(t, srv, kind, old, title, twin, dst, ours)
	base, err := os.ReadFile(filepath.Join(rigDev, "apograph-"+kind+"-"+kind+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "apograph.yaml")
	with := strings.Replace(string(base), "quarantine:\n", "quarantine:\n  destination_dir: "+rigReplaced+"\n", 1)
	if err := os.WriteFile(cfg, []byte(with), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-c", cfg, "run", "--move", "--no-list", "--performer", "Rig Other"}
	out, err := run(t, args...)
	if err != nil || !strings.Contains(out, "REPLACE "+old) || !strings.Contains(out, "higher bitrate") {
		t.Fatalf("dry run: %v\n%s", err, out)
	}

	if out, err := runCut(t, "generate: ", append(args, "--commit")...); err == nil || !strings.Contains(err.Error(), "cut off") {
		t.Fatalf("not cut: %v\n%s", err, out)
	}
	if out, err := run(t, "-c", cfg, "undo", "--commit"); err != nil {
		t.Fatalf("undo: %v\n%s", err, out)
	}
	if h, err := files.Oshash(ctx, dst, old); err != nil || h != theirs {
		t.Fatalf("after undo the old file is %s, %v", h, err)
	}
	found, err := srv.ScenesByOshash(ctx, []string{theirs})
	if err != nil || found[theirs].ID != scene || found[theirs].Details != "curated by hand" {
		t.Fatalf("after undo the old file is not on its curated scene %s: %+v %v", scene, found[theirs], err)
	}

	out, err = run(t, append(args, "--commit")...)
	if err != nil || !strings.Contains(out, "replaced "+old) || !strings.Contains(out, "quarantined 1") {
		t.Fatalf("replace: %v\n%s", err, out)
	}
	found, err = srv.ScenesByOshash(ctx, []string{ours})
	if err != nil {
		t.Fatal(err)
	}
	sc := found[ours]
	if sc.ID != scene || sc.Title != title || sc.Details != "curated by hand" || len(sc.Files) != 1 {
		t.Fatalf("the curated scene %s did not keep its metadata with the new file alone: %+v", scene, sc)
	}
	all, err := srv.AllScenes(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("%d scenes on the destination, %v", len(all), err)
	}
	if got := listing(t, dst, "/srv/curated/videos"); strings.Count(got, ".mp4") != 1 || !strings.Contains(got, title) || strings.Contains(got, "(2)") {
		t.Fatalf("the library has\n%s", got)
	}
	if h, err := files.Oshash(ctx, dst, rigTwin); old == rigTwin && (err != nil || h != ours) {
		t.Fatalf("the new file did not get the old one's name: %s %v", h, err)
	}
	if out, err := run(t, "-c", cfg, "quarantine"); err != nil || !strings.Contains(out, "destination: "+rigReplaced) || !strings.Contains(out, "source: ") {
		t.Fatalf("quarantine: %v\n%s", err, out)
	}
	if out, err := run(t, "-c", cfg, "doctor"); err != nil || strings.Contains(out, "\nfail") {
		t.Fatalf("doctor: %v\n%s", err, out)
	}
	var plan replanReport
	if out, err := run(t, "-c", cfg, "--json", "replan", "--performer", "Rig Other"); err != nil || json.Unmarshal([]byte(out), &plan) != nil || plan.Files != 1 || plan.Committed {
		t.Fatalf("replan --json: %v\n%s", err, out)
	}
	var cleared unmatchReport
	if out, err := run(t, "-c", cfg, "--json", "unmatch", scene); err != nil || json.Unmarshal([]byte(out), &cleared) != nil || len(cleared.Scenes) != 1 || cleared.Committed {
		t.Fatalf("unmatch --json: %v\n%s", err, out)
	}
	today, aged := rigReplaced+"/"+time.Now().Format(steps.DayLayout), rigReplaced+"/2000-01-01"
	if _, err := dst.Run(ctx, "mv", today, aged); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "-c", cfg, "quarantine", "purge", "--commit"); err != nil || !strings.Contains(out, "deleted 1 file ") || strings.Contains(out, "KEEP") {
		t.Fatalf("purge: %v\n%s", err, out)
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
		if err := os.WriteFile(cfg, []byte(regexp.MustCompile(`(?m)^same_scene:.*$`).ReplaceAllString(string(base), "")+"\nsame_scene: "+same+"\n"), 0o600); err != nil {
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
	if out, err := run(t, args...); err != nil || !strings.Contains(out, "1 file to bring over") || !strings.Contains(out, "[RS-101] (2).mp4") {
		t.Fatalf("keep_both dry run: %v\n%s", err, out)
	}

	pair, _ := json.Marshal(map[string]string{ours: theirs})
	decide(`{keep_destination: ` + string(pair) + `}`)
	out, err = run(t, args...)
	if err != nil || !strings.Contains(out, "the destination keeps another encode") || !strings.Contains(out, "0 files to bring over") {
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
