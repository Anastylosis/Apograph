package steps

import (
	"context"
	sum "crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/local"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/memserver"
)

// shellFS is a local host that runs commands, as an SSH host would.
type shellFS struct{ local.FS }

func (shellFS) Run(ctx context.Context, argv ...string) ([]byte, error) {
	if runtime.GOOS == "windows" { // which has no such commands
		last := argv[len(argv)-1]
		if last == "true" {
			return nil, nil
		}
		data, err := os.ReadFile(last)
		return fmt.Appendf(nil, "%x  %s\n", sum.Sum256(data), last), err
	}
	return exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
}

func (shellFS) Stream(context.Context, io.Reader, func(string), ...string) error { return nil }

type verifyRig struct {
	env      *Env
	src, dst string
	inputs   []plan.Input
	rows     []plan.Row
	dstSrv   *memserver.Server
	jdir     string
}

// newVerifyRig has three source files: one whose copy is whole on the
// destination, one whose copy differs past the oshash's reach, and one the
// destination lacks.
func newVerifyRig(t *testing.T) *verifyRig {
	t.Helper()
	if _, err := exec.LookPath("sha256sum"); err != nil && runtime.GOOS != "windows" {
		t.Skip("no sha256sum")
	}
	root := fstest.TempDir(t)
	r := &verifyRig{src: path.Join(root, "src"), dst: path.Join(root, "dst"), jdir: fstest.TempDir(t)}
	srcMap, _ := pathmap.New(map[string]string{"/media": r.src})
	dstMap, _ := pathmap.New(map[string]string{"/data": r.dst})
	r.dstSrv = memserver.New()
	srcSrv := memserver.New()
	studio := r.dstSrv.AddStudio("S", "")

	good, bad := video("g"), video("b")
	// Same size, head and tail as bad: the same oshash, other bytes.
	badCopy := []byte(bad)
	badCopy[len(badCopy)/2] ^= 1
	put(t, path.Join(r.src, "in", "good.mp4"), good)
	put(t, path.Join(r.src, "in", "good.en.srt"), "subs")
	put(t, path.Join(r.src, "in", "bad.mp4"), bad)
	put(t, path.Join(r.src, "in", "new.mp4"), video("n"))
	put(t, path.Join(r.dst, "videos", "Good.mp4"), good)
	put(t, path.Join(r.dst, "videos", "Good.en.srt"), "subs")
	put(t, path.Join(r.dst, "videos", "Bad.mp4"), string(badCopy))

	for _, f := range []struct{ name, data, dst string }{{"good", good, "Good"}, {"bad", bad, "Bad"}, {"new", video("n"), ""}} {
		h := files.OshashBytes([]byte(f.data))
		sc := server.Scene{Title: "Source " + f.name, Files: []server.File{{Path: "/media/in/" + f.name + ".mp4", Size: int64(len(f.data)), Oshash: h}}}
		sc.ID = srcSrv.AddScene(sc, "", nil, nil)
		r.inputs = append(r.inputs, plan.Input{Scene: sc})
		r.rows = append(r.rows, plan.Row{SceneID: sc.ID, Src: path.Join(r.src, "in", f.name+".mp4"), Size: int64(len(f.data)), Oshash: h})
		if f.dst != "" {
			r.dstSrv.AddScene(server.Scene{Files: []server.File{{Path: "/data/videos/" + f.dst + ".mp4", Size: int64(len(f.data)), Oshash: h}}}, studio, nil, nil)
		}
	}
	r.env = &Env{Src: srcSrv, Dst: r.dstSrv, SrcFS: shellFS{}, DstFS: shellFS{}, SrcPaths: srcMap, DstPaths: dstMap}
	return r
}

func TestVerifyAndQuarantine(t *testing.T) {
	r := newVerifyRig(t)
	quick, err := Verify(ctx, r.env, r.rows, r.inputs, false)
	if err != nil {
		t.Fatal(err)
	}
	if !quick[0].Verified() || !quick[1].Verified() || quick[2].Verified() {
		t.Fatalf("without checksums: %+v", quick)
	}
	checks, err := Verify(ctx, r.env, r.rows, r.inputs, true)
	if err != nil {
		t.Fatal(err)
	}
	if !checks[0].Verified() || len(checks[0].Checksum) != 64 || len(checks[0].Sidecars) != 1 ||
		!strings.Contains(checks[1].Problem, "contents differ") || !strings.Contains(checks[2].Problem, "no file with this oshash") {
		t.Fatalf("%+v", checks)
	}

	j, err := journal.Open(r.jdir, "test")
	if err != nil {
		t.Fatal(err)
	}
	r.env.Journal = j
	qdir := path.Join(r.src, ".quarantine")
	q, err := Quarantine(ctx, r.env, qdir, "2026-12-20", checks)
	if err != nil || q.Files != 1 {
		t.Fatalf("%+v %v", q, err)
	}
	moved := QuarantinePath(qdir, "2026-12-20", path.Join(r.src, "in", "good.mp4"))
	if present(path.Join(r.src, "in", "good.mp4")) || present(path.Join(r.src, "in", "good.en.srt")) || !present(moved) ||
		!present(files.WithSuffix(moved, "en.srt")) || !present(path.Join(r.src, "in", "bad.mp4")) {
		t.Fatal("quarantined the wrong files")
	}
	// Undo puts them back.
	j.Abandon()
	if _, err := journal.Undo(ctx, j.Path(), map[string]files.FS{"source": local.FS{}}, false); err != nil {
		t.Fatal(err)
	}
	if !present(path.Join(r.src, "in", "good.mp4")) || !present(path.Join(r.src, "in", "good.en.srt")) || present(moved) {
		t.Fatal("undo did not restore")
	}
}

// A subtitle the destination's copy lacks comes over before the video goes,
// and undo takes it back; one that differs there stays, and is reported.
func TestBringSubtitles(t *testing.T) {
	r := newVerifyRig(t)
	in, out := path.Join(r.src, "in"), path.Join(r.dst, "videos")
	put(t, path.Join(in, "good.ja.srt"), "missing there")
	put(t, path.Join(in, "good.pl.srt"), "ours")

	checks, err := Verify(ctx, r.env, r.rows[:1], r.inputs, true)
	if err != nil || len(checks[0].Bring) != 0 || len(checks[0].Left) != 2 {
		t.Fatalf("subtitles not carried: %+v %v", checks, err)
	}
	r.env.Sidecars = true
	put(t, path.Join(out, "Good.pl.srt"), "theirs")
	if checks, err = Verify(ctx, r.env, r.rows[:1], r.inputs, true); err != nil {
		t.Fatal(err)
	}
	c := checks[0]
	if !slices.Equal(c.Bring, []string{path.Join(in, "good.ja.srt")}) || !slices.Equal(c.Left, []string{path.Join(in, "good.pl.srt")}) || len(c.Sidecars) != 1 {
		t.Fatalf("%+v", c)
	}
	if r.env.Journal, err = journal.Open(r.jdir, "test"); err != nil {
		t.Fatal(err)
	}
	n, err := BringSubtitles(ctx, r.env, checks)
	if err != nil || n != 1 || len(r.dstSrv.Scanned) != 1 || r.dstSrv.Scanned[0][0] != "/data/videos" {
		t.Fatalf("%d %v %v", n, err, r.dstSrv.Scanned)
	}
	if b, _ := os.ReadFile(path.Join(out, "Good.ja.srt")); string(b) != "missing there" {
		t.Fatalf("brought %q", b)
	}
	if _, err := Quarantine(ctx, r.env, path.Join(r.src, ".quarantine"), "2026-12-20", checks); err != nil {
		t.Fatal(err)
	}
	if present(path.Join(in, "good.ja.srt")) || present(path.Join(in, "good.en.srt")) || !present(path.Join(in, "good.pl.srt")) {
		t.Fatal("the wrong subtitles went")
	}
	if b, _ := os.ReadFile(path.Join(out, "Good.pl.srt")); string(b) != "theirs" {
		t.Fatalf("overwrote the destination's subtitle: %q", b)
	}
	r.env.Journal.Abandon()
	if _, err := journal.Undo(ctx, r.env.Journal.Path(), map[string]files.FS{"source": local.FS{}, "destination": local.FS{}}, false); err != nil {
		t.Fatal(err)
	}
	if !present(path.Join(in, "good.ja.srt")) || present(path.Join(out, "Good.ja.srt")) || !present(path.Join(in, "good.mp4")) {
		t.Fatal("undo did not restore")
	}
}

func TestVerifyMetadata(t *testing.T) {
	r := newVerifyRig(t)
	// A destination scene with no studio, performers, ids or title of its
	// own: only a source with no metadata either may let go.
	bare := memserver.New()
	for _, sc := range r.dstSrv.Scenes() {
		sc.Studio = nil
		sc.Title = "Good"
		bare.AddScene(sc, "", nil, nil)
	}
	r.env.Dst = bare
	checks, err := Verify(ctx, r.env, r.rows[:1], r.inputs, false)
	if err != nil || !strings.Contains(checks[0].Problem, "no metadata") {
		t.Fatalf("%+v %v", checks, err)
	}
	r.inputs[0].Scene.Title = ""
	if checks, _ = Verify(ctx, r.env, r.rows[:1], r.inputs, false); !checks[0].Verified() {
		t.Fatalf("source without metadata: %+v", checks)
	}
	// In the unidentified folder no metadata is carried, so none is asked.
	r.inputs[0].Scene.Title = "Source good"
	r.env.Rules.UnidentifiedDir = "_unidentified"
	unnamed := memserver.New()
	sc := bare.Scenes()[0]
	sc.Files[0].Path = "/data/videos/W/_unidentified/Good.mp4"
	unnamed.AddScene(sc, "", nil, nil)
	put(t, path.Join(r.dst, "videos", "W", "_unidentified", "Good.mp4"), video("g"))
	r.env.Dst = unnamed
	if checks, _ = Verify(ctx, r.env, r.rows[:1], r.inputs, false); !checks[0].Verified() {
		t.Fatalf("unidentified: %+v", checks)
	}
}

func TestPurgeAndRestore(t *testing.T) {
	r := newVerifyRig(t)
	qdir := path.Join(r.src, ".quarantine")
	day := QuarantineDay(qdir, "2026-12-01")
	keep := QuarantinePath(qdir, "2026-12-01", path.Join(r.src, "in", "bad.mp4"))
	gone := QuarantinePath(qdir, "2026-12-01", path.Join(r.src, "old", "good.mp4"))
	for from, to := range map[string]string{path.Join(r.src, "in", "good.mp4"): gone, path.Join(r.src, "in", "good.en.srt"): files.WithSuffix(gone, "en.srt")} {
		if err := os.MkdirAll(path.Dir(to), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	put(t, keep, "not on the destination at all")
	put(t, path.Join(QuarantineDay(qdir, "2026-12-19"), "x"), "recent")
	put(t, path.Join(qdir, "notes.txt"), "not a day")

	days, err := Days(ctx, local.FS{}, qdir, 14, time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC))
	if err != nil || len(days) != 2 || !days[0].Due || days[1].Due || days[0].Files != 3 {
		t.Fatalf("%+v %v", days, err)
	}
	doomed, err := PlanPurge(ctx, r.env, day, nil)
	if err != nil {
		t.Fatal(err)
	}
	verdict := map[string]string{}
	for _, d := range doomed {
		verdict[path.Base(d.Path)] = d.Problem
	}
	if verdict["good.mp4"] != "" || verdict["good.en.srt"] != "" || !strings.Contains(verdict["bad.mp4"], "no longer has") {
		t.Fatalf("%+v", doomed)
	}

	// Restore what purge would keep, then purge the rest.
	rs, err := PlanRestore(ctx, local.FS{}, day, path.Dir(keep))
	if err != nil || len(rs) != 1 || !strings.Contains(rs[0].Problem, "target exists") {
		t.Fatalf("restore over a taken name: %+v %v", rs, err)
	}
	if err := os.Remove(path.Join(r.src, "in", "bad.mp4")); err != nil {
		t.Fatal(err)
	}
	if rs, err = PlanRestore(ctx, local.FS{}, day, path.Dir(keep)); err != nil || rs[0].Problem != "" || rs[0].To != path.Join(r.src, "in", "bad.mp4") {
		t.Fatalf("%+v %v", rs, err)
	}
	j, err := journal.Open(r.jdir, "test")
	if err != nil {
		t.Fatal(err)
	}
	r.env.Journal = j
	if dirs, err := Restore(ctx, r.env, day, rs); err != nil || len(dirs) != 1 {
		t.Fatalf("%v %v", dirs, err)
	}
	if err := j.Finish(); err != nil {
		t.Fatal(err)
	}
	if doomed, err = PlanPurge(ctx, r.env, day, nil); err != nil {
		t.Fatal(err)
	}
	q, err := Purge(ctx, r.env, day, doomed)
	if err != nil || q.Files != 2 || present(day) || !present(path.Join(r.src, "in", "bad.mp4")) {
		t.Fatalf("%+v %v", q, err)
	}
}

func TestRestoreOneFileAndPurgeSubtitles(t *testing.T) {
	r := newVerifyRig(t)
	qdir := path.Join(r.src, ".quarantine")
	day := QuarantineDay(qdir, "2026-12-01")
	video := QuarantinePath(qdir, "2026-12-01", path.Join(r.src, "back", "scene.mp4"))
	put(t, video, "not on the destination at all, so purge keeps it")
	put(t, files.WithSuffix(video, "srt"), "plain")
	put(t, files.WithSuffix(video, "en.srt"), "english")
	put(t, path.Join(path.Dir(video), "tiny"), "x")

	doomed, err := PlanPurge(ctx, r.env, day, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range doomed {
		if d.Problem == "" {
			t.Errorf("purge would delete %s", d.Path)
		}
	}
	rs, err := PlanRestore(ctx, local.FS{}, day, video)
	if err != nil || len(rs) != 3 {
		t.Fatalf("%+v %v", rs, err)
	}
}

// countingFS records the commands it runs, and may lack ionice.
type countingFS struct {
	shellFS
	mu       *sync.Mutex
	ran      *[]string
	noIonice bool
}

func (c countingFS) Run(ctx context.Context, argv ...string) ([]byte, error) {
	line := strings.Join(argv, " ")
	c.mu.Lock()
	*c.ran = append(*c.ran, line)
	c.mu.Unlock()
	if strings.Contains(line, "ionice") {
		if c.noIonice {
			return nil, exec.ErrNotFound
		}
		// Not every test machine has it; what follows it is what matters.
		argv = argv[6:]
	}
	return c.shellFS.Run(ctx, argv...)
}

func TestGentleVerify(t *testing.T) {
	r := newVerifyRig(t)
	var mu sync.Mutex
	var src, dst []string
	r.env.SrcFS = countingFS{mu: &mu, ran: &src}
	r.env.DstFS = countingFS{mu: &mu, ran: &dst, noIonice: true}
	r.env.Gentle = true
	checks, err := Verify(ctx, r.env, r.rows, r.inputs, true)
	if err != nil || !checks[0].Verified() || checks[1].Verified() {
		t.Fatalf("%v %+v", err, checks)
	}
	if last := src[len(src)-1]; !strings.HasPrefix(last, "nice -n 19 ionice -c 3 sha256sum ") {
		t.Errorf("source ran %q", last)
	}
	if last := dst[len(dst)-1]; !strings.HasPrefix(last, "nice -n 19 sha256sum ") {
		t.Errorf("destination ran %q", last)
	}
}

func TestBandwidthShare(t *testing.T) {
	if got := (&Env{}).limit(4); got != nil {
		t.Errorf("no limit: %v", got)
	}
	if got := (&Env{BWLimit: 80 << 20}).limit(4); len(got) != 1 || got[0] != "--bwlimit=20480" {
		t.Errorf("%v", got)
	}
	if got := (&Env{BWLimit: 1024}).limit(4); got[0] != "--bwlimit=1" {
		t.Errorf("a share must never round to unlimited: %v", got)
	}
}

func TestSetAsideTwiceInADay(t *testing.T) {
	r := newVerifyRig(t)
	qdir := path.Join(r.src, ".q")
	src := r.rows[0].Src
	j, err := journal.Open(r.jdir, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Finish() }()
	r.env.Journal = j
	for _, folder := range []string{"2026-12-20", "2026-12-20_2", "2026-12-20_3"} {
		put(t, src, video("g"))
		if q, err := Quarantine(ctx, r.env, qdir, "2026-12-20", []Check{{Src: src, Size: r.rows[0].Size}}); err != nil || q.Files != 1 {
			t.Fatalf("%+v %v", q, err)
		}
		if !present(QuarantinePath(qdir, folder, src)) {
			t.Fatalf("nothing in %s", folder)
		}
	}
	days, err := Days(ctx, local.FS{}, qdir, 14, time.Date(2027, 1, 3, 9, 0, 0, 0, time.UTC))
	if err != nil || len(days) != 3 || !days[0].Due || !days[2].Due {
		t.Fatalf("%+v %v", days, err)
	}
	day := QuarantineDay(qdir, "2026-12-20_2")
	if rs, err := PlanRestore(ctx, local.FS{}, day, day); err != nil || len(rs) != 1 || rs[0].To != src {
		t.Fatalf("%+v %v", rs, err)
	}
	for _, bad := range []string{"2026-12-20_", "2026-12-20_1", "2026-12-20_02", "2026-12-20_x", "2026-13-01", "x"} {
		if _, err := ParseDay(bad); err == nil {
			t.Errorf("%q passed for a day", bad)
		}
	}
}

func TestConfirmOshash(t *testing.T) {
	r := newVerifyRig(t)
	checks, err := Verify(ctx, r.env, r.rows, r.inputs, false)
	if err != nil {
		t.Fatal(err)
	}
	// These files are smaller than the oshash's two chunks, so it covers
	// them whole and sees the copy that differs in the middle; on a video
	// only the head and tail are read, as the docs say.
	if err := ConfirmOshash(ctx, r.env, checks); err != nil || !checks[0].Verified() ||
		!strings.Contains(checks[1].Problem, "oshash on disk") || checks[2].Verified() {
		t.Fatalf("%v %+v", err, checks)
	}
	// A file that changed at its start since the server hashed it fails.
	checks, err = Verify(ctx, r.env, r.rows, r.inputs, false)
	if err != nil {
		t.Fatal(err)
	}
	put(t, checks[0].Dst, "X"+video("g")[1:])
	if err := ConfirmOshash(ctx, r.env, checks); err != nil || checks[0].Verified() || !strings.Contains(checks[0].Problem, "oshash on disk") {
		t.Fatalf("%v %+v", err, checks[0])
	}
}
