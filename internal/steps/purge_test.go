package steps

import (
	"encoding/json"
	"os"
	"path"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/memserver"
)

func putRecord(t *testing.T, quarantined string, r record) {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	put(t, quarantined+recordSuffix, string(b))
}

// A source file quarantined against a destination copy that a better
// encode replaced since: purge follows the replacements to the file there
// now, and goes by that one.
func TestPurgeFollowsReplacements(t *testing.T) {
	root := fstest.TempDir(t)
	src, dst := path.Join(root, "src"), path.Join(root, "dst")
	srcMap, _ := pathmap.New(map[string]string{"/media": src})
	dstMap, _ := pathmap.New(map[string]string{"/data": dst})
	dstSrv := memserver.New()
	env := &Env{
		Dst: dstSrv, SrcFS: shellFS{}, DstFS: shellFS{}, SrcPaths: srcMap, DstPaths: dstMap,
		Quarantine: path.Join(src, ".q"), DstQuarantine: path.Join(dst, ".q"),
	}
	const day = "2026-12-01"
	srcDay := QuarantineDay(env.Quarantine, day)

	// The source's file, its subtitle, and a worse encode set aside for it.
	orig := QuarantinePath(env.Quarantine, day, path.Join(src, "in", "scene.mkv"))
	put(t, orig, video("d"))
	put(t, files.WithSuffix(orig, "en.srt"), "subs")
	twin := QuarantinePath(env.Quarantine, day, path.Join(src, "in", "scene 480p.mp4"))
	put(t, twin, video("t"))
	putRecord(t, twin, record{Kept: hashOf("d"), Path: path.Join(dst, "videos", "scene.mkv")})

	// On the destination its copy d made way for n, by a record written
	// before records named the replaced file.
	newer := path.Join(dst, "videos", "scene.mp4")
	put(t, newer, video("n"))
	dstSrv.AddScene(server.Scene{Files: []server.File{{Path: "/data/videos/scene.mp4", Size: int64(len(video("n"))), Oshash: hashOf("n")}}}, "", nil, nil)
	aside := QuarantinePath(env.DstQuarantine, "2026-12-05", path.Join(dst, "videos", "scene.mkv"))
	put(t, aside, video("d"))
	putRecord(t, aside, record{Kept: hashOf("n"), Path: newer})

	view, err := env.DestinationQuarantine()
	if err != nil {
		t.Fatal(err)
	}
	verdicts := func(reps Replacements) map[string]Doomed {
		t.Helper()
		doomed, err := PlanPurge(ctx, env, srcDay, reps)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]Doomed{}
		for _, d := range doomed {
			out[path.Base(d.Path)] = d
		}
		return out
	}

	got := verdicts(nil)
	if !strings.Contains(got["scene.mkv"].Problem, "no longer has") || got["scene 480p.mp4"].Problem == "" {
		t.Fatalf("without the replacements: %+v", got)
	}
	reps, err := ReadReplacements(ctx, view)
	if err != nil || reps[hashOf("d")].Kept != hashOf("n") {
		t.Fatalf("%+v %v", reps, err)
	}
	got = verdicts(reps)
	for _, name := range []string{"scene.mkv", "scene 480p.mp4"} {
		if d := got[name]; d.Problem != "" || d.SupersededBy != newer {
			t.Errorf("%s: %+v", name, d)
		}
	}
	if !strings.Contains(got["scene.en.srt"].Problem, "no longer has this subtitle") {
		t.Errorf("the destination has lost the subtitle: %+v", got["scene.en.srt"])
	}
	put(t, files.WithSuffix(newer, "en.srt"), "subs")
	if d := verdicts(reps)["scene.en.srt"]; d.Problem != "" {
		t.Errorf("the subtitle stays: %+v", d)
	}

	// n made way for m in turn.
	best := path.Join(dst, "videos", "scene 2160p.mp4")
	put(t, best, video("m"))
	if err := dstSrv.ForgetFiles(ctx, dstSrv.Scenes()[0].Files); err != nil {
		t.Fatal(err)
	}
	dstSrv.AddScene(server.Scene{Files: []server.File{{Path: "/data/videos/scene 2160p.mp4", Size: int64(len(video("m"))), Oshash: hashOf("m")}}}, "", nil, nil)
	aside2 := QuarantinePath(env.DstQuarantine, "2026-12-09", newer)
	if err := os.MkdirAll(path.Dir(aside2), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(newer, aside2); err != nil {
		t.Fatal(err)
	}
	putRecord(t, aside2, record{Kept: hashOf("m"), Path: best, Replaced: hashOf("n")})
	if reps, err = ReadReplacements(ctx, view); err != nil {
		t.Fatal(err)
	}
	if d := verdicts(reps)["scene.mkv"]; d.Problem != "" || d.SupersededBy != best {
		t.Errorf("two replacements on: %+v", d)
	}

	// With the last one gone nothing stands in for the file.
	if err := os.Remove(best); err != nil {
		t.Fatal(err)
	}
	if d := verdicts(reps)["scene.mkv"]; d.Problem == "" || d.SupersededBy != "" {
		t.Errorf("the replacement is gone: %+v", d)
	}

	put(t, best, video("m"))
	put(t, files.WithSuffix(best, "en.srt"), "subs")
	doomed, err := PlanPurge(ctx, env, srcDay, reps)
	if err != nil {
		t.Fatal(err)
	}
	q, err := Purge(ctx, env, srcDay, doomed)
	if err != nil || q.Files != 3 || present(srcDay) {
		t.Fatalf("purge: %+v %v", q, err)
	}
}
