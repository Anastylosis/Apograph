//go:build integration

package cli

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	covego "github.com/Anastylosis/cove-go"
	stashgo "github.com/Anastylosis/stash-go"

	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/cove"
	"github.com/Anastylosis/Apograph/internal/server/stash"
	"github.com/Anastylosis/shared/sshconn"
)

const rigDev = "../../dev"

func rigHost(t *testing.T, port string) *ssh.Host {
	t.Helper()
	p, _ := strconv.Atoi(port)
	h, err := ssh.Dial(context.Background(), sshconn.Config{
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
	if _, err := dst.Run(ctx, "sh", "-c", "rm -rf /srv/curated/videos/* /srv/curated/incoming/* /srv/curated/photos /srv/curated/performers "+
		"/srv/stash-generated/screenshots/* /srv/stash-generated/vtt/*"); err != nil {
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
	cid, err := cc.StartClean(ctx, covego.CleanOptions{WholeLibrary: true})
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

	listFile := filepath.Join(rigDev, "list.yaml")
	if err := os.Remove(listFile); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	// The first pair runs by name, which puts the names on the list; the
	// others sync that list. All copy: the move has its own test.
	for i, pair := range [][2]string{{"stash", "cove"}, {"cove", "stash"}, {"stash", "stash"}, {"cove", "cove"}} {
		cfg := filepath.Join(rigDev, "apograph-"+pair[0]+"-"+pair[1]+".yaml")
		args := []string{"-c", cfg, "run", "--copy", "--performer", "Rig Woman", "--studio", "Rig Network"}
		if i > 0 {
			args = []string{"-c", cfg, "sync", "--copy"}
			if out, err := run(t, "-c", cfg, "list", "add", "--performer", "Rig Nobody"); err != nil {
				t.Fatalf("list add: %v\n%s", err, out)
			}
		}
		out, err := run(t, args...)
		if err != nil || !strings.Contains(out, "6 files to bring over") {
			t.Fatalf("%v dry run: %v\n%s", pair, err, out)
		}
		if i > 0 && (!strings.Contains(out, "the source has no performer Rig Nobody") ||
			!strings.Contains(out, "performer Rig Woman: 6 files") || !strings.Contains(out, "0 of 2 entries up to date")) {
			t.Fatalf("%v sync dry run:\n%s", pair, out)
		}
		if got := destinationPaths(t, pair[1]); len(got) != 0 {
			t.Fatalf("%v: the dry run changed the destination: %v", pair, got)
		}
		out, err = run(t, append(args, "--commit")...)
		if err != nil || !strings.Contains(out, "placed 6 files") || !strings.Contains(out, "verified 6 of 6 new files") {
			t.Fatalf("%v: %v\n%s", pair, err, out)
		}
		checkReport(t, pair, out)
		checkExtras(t, pair, dst, out)
		checkList(t, pair, i == 0, out, listFile)
		if got := destinationPaths(t, pair[1]); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%v: destination has\n%s\nwant\n%s", pair, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if out, err := run(t, args...); err != nil || !strings.Contains(out, "0 files to bring over") || !strings.Contains(out, "6 already on the destination") ||
			(i > 0 && !strings.Contains(out, "2 of 2 entries up to date")) {
			t.Fatalf("%v rerun: %v\n%s", pair, err, out)
		}
		if out, err := run(t, append(args, "--commit")...); err != nil || !strings.Contains(out, "placed 0 files") || strings.Contains(out, "report:") {
			t.Fatalf("%v committed rerun: %v\n%s", pair, err, out)
		}
		if out, err := dst.Run(ctx, "find", "/srv/curated/incoming", "-type", "f"); err != nil || len(out) != 0 {
			t.Fatalf("%v: staging not emptied: %s %v", pair, out, err)
		}
		checkSubtitles(t, pair)
		srv := openDestination(t, pair[1])
		checkMetadata(t, pair, srv)
		checkReplanAndUnmatch(t, pair, cfg, i > 0, srv)
		resetDestination(t, dst)
	}
}

// checkExtras checks the steps after the metadata: subtitles, flatten,
// previews, generate, photo sets and links.
func checkExtras(t *testing.T, pair [2]string, dst *ssh.Host, out string) {
	t.Helper()
	ctx := context.Background()
	exists := func(p string) bool {
		_, err := dst.Stat(ctx, p)
		return err == nil
	}
	toStash := pair[1] == "stash"
	if got := exists("/srv/curated/videos/Rig Solo/2021/2021-05-06 - Rig Woman, Rig Other - Scene One [RS-101].en.srt"); !got {
		t.Errorf("%v: subtitles placed: %v", pair, got)
	}
	if !strings.Contains(out, "flatten: 1 studio relinked, 0 brands created, 1 deleted") {
		t.Errorf("%v: flatten:\n%s", pair, out)
	}
	if got := regexp.MustCompile(`previews: [1-9][0-9]* files copied`).MatchString(out); got != (pair == [2]string{"stash", "stash"}) {
		t.Errorf("%v: previews:\n%s", pair, out)
	}
	if !strings.Contains(out, "generated for 6 scenes") {
		t.Errorf("%v: generate:\n%s", pair, out)
	}
	if toStash {
		if !strings.Contains(out, "photo sets: 1 placed; 1 gallery and 2 images tagged") ||
			!exists("/srv/curated/photos/Rig Woman/set one.zip") || exists("/srv/curated/photos/Rig Woman/notes.zip") {
			t.Errorf("%v: photo sets:\n%s", pair, out)
		}
	} else if !strings.Contains(out, "skipped photos: the destination server: not supported") {
		t.Errorf("%v: photo sets not skipped:\n%s", pair, out)
	}
	link := "/srv/curated/performers/Rig Woman/Rig Solo/2021-05-06 - Scene One [RS-101].mp4"
	if !strings.Contains(out, "links: ") || !exists(link) || exists("/srv/curated/performers/Rig Man") {
		t.Errorf("%v: links:\n%s", pair, out)
	}
}

// checkSubtitles checks that the server shows Scene One's subtitle, under its
// final name only, and that Cove made no text of it.
func checkSubtitles(t *testing.T, pair [2]string) {
	t.Helper()
	ctx := context.Background()
	const video = "/media/videos/Rig Solo/2021/2021-05-06 - Rig Woman, Rig Other - Scene One [RS-101]"
	if pair[1] == "stash" {
		c := stashgo.NewClient(os.Getenv("STASH_DST_URL"), stashgo.WithAPIKey(os.Getenv("STASH_DST_API_KEY")))
		raw, err := c.Execute(ctx, `query($p: String!) { findScenes(scene_filter: {path: {value: $p, modifier: INCLUDES}}) { scenes { captions { language_code caption_type } } } }`,
			map[string]any{"p": video})
		if err != nil || strings.Count(string(raw), `"language_code":"en"`) != 1 {
			t.Errorf("%v: subtitles: %s %v", pair, raw, err)
		}
		return
	}
	c := covego.NewClient(os.Getenv("COVE_DST_URL"), covego.WithLogin(os.Getenv("COVE_DST_USER"), os.Getenv("COVE_DST_PASSWORD")))
	v, err := c.FindVideoByPath(ctx, video+".mp4")
	if err != nil {
		t.Fatal(err)
	}
	if v, err = c.GetVideo(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if caps := v.Files[0].Captions; len(caps) != 1 || caps[0].Filename != filepath.Base(video)+".en.srt" {
		t.Errorf("%v: subtitles: %+v", pair, caps)
	}
	if texts, err := c.FindTextsByPath(ctx, "/media/videos/"); err != nil || len(texts) != 0 {
		t.Errorf("%v: texts made of subtitles: %+v %v", pair, texts, err)
	}
}

// checkList checks that a run put its names on the list and a sync added
// nothing.
func checkList(t *testing.T, pair [2]string, byName bool, out, listFile string) {
	t.Helper()
	added := strings.Contains(out, "added to the list: performer Rig Woman") && strings.Contains(out, "added to the list: studio Rig Network")
	if byName != added || (!byName && strings.Contains(out, "added to the list")) {
		t.Errorf("%v: list additions:\n%s", pair, out)
	}
	entries, err := list.Load(listFile)
	if err != nil {
		t.Fatal(err)
	}
	want := []list.Entry{{Performer: "Rig Woman"}, {Studio: "Rig Network"}}
	if !byName {
		want = append(want, list.Entry{Performer: "Rig Nobody"})
	}
	if !reflect.DeepEqual(entries, want) {
		t.Errorf("%v: the list is %+v", pair, entries)
	}
}

func openDestination(t *testing.T, kind string) server.Server {
	t.Helper()
	ctx := context.Background()
	var srv server.Server
	var err error
	switch kind {
	case "stash":
		srv, err = stash.Open(ctx, stash.Options{URL: os.Getenv("STASH_DST_URL"), APIKey: os.Getenv("STASH_DST_API_KEY")})
	case "cove":
		srv, err = cove.Open(ctx, cove.Options{URL: os.Getenv("COVE_DST_URL"), Username: os.Getenv("COVE_DST_USER"), Password: os.Getenv("COVE_DST_PASSWORD")})
	}
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func checkReport(t *testing.T, pair [2]string, out string) {
	t.Helper()
	_, path, ok := strings.Cut(out, "report: ")
	path, _, _ = strings.Cut(path, "\n")
	if !ok {
		t.Fatalf("%v: no report in\n%s", pair, out)
	}
	data, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"identify skipped: the destination server has no stash-boxes set up",
		"metadata copied from the source (the stash-boxes could not match): 1; blank scenes filled: 3",
		"phashes copied from the source: 6",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("%v: report lacks %q:\n%s", pair, want, data)
		}
	}
}

func checkMetadata(t *testing.T, pair [2]string, srv server.Server) {
	t.Helper()
	scenes, err := srv.ScenesByPerformer(context.Background(), "Rig Woman")
	if err != nil {
		t.Fatalf("%v: %v", pair, err)
	}
	titles := map[string]server.Scene{}
	for _, sc := range scenes {
		titles[sc.Title] = sc
		for _, f := range sc.Files {
			if f.Phash == "" {
				t.Errorf("%v: %s has no phash", pair, f.Path)
			}
		}
	}
	if len(scenes) != 4 || titles["Scene Two: The Sequel"].ID == "" || titles["Same Scene"].ID == "" {
		t.Errorf("%v: filled scenes: %v", pair, slices.Collect(maps.Keys(titles)))
	}
	one := titles["Scene One"]
	var names []string
	for _, p := range one.Performers {
		names = append(names, p.Name)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "Rig Other,Rig Woman" || one.Code != "RS-101" || !slices.Contains(one.Tags, rigTag) ||
		one.Studio == nil || one.Studio.Name != "Rig Solo" || len(one.StashIDs) != 1 || one.StashIDs[0].ID != rigIDs["scene"] {
		t.Errorf("%v: copied scene: %+v", pair, one)
	}
	for _, p := range one.Performers {
		if p.Name == "Rig Woman" && (len(p.StashIDs) != 1 || p.StashIDs[0].ID != rigIDs["Rig Woman"]) {
			t.Errorf("%v: performer created without its stash id: %+v", pair, p)
		}
	}
}

func checkReplanAndUnmatch(t *testing.T, pair [2]string, cfg string, fromList bool, srv server.Server) {
	t.Helper()
	ctx := context.Background()
	scenes, err := srv.ScenesByPerformer(ctx, "Rig Woman")
	if err != nil {
		t.Fatal(err)
	}
	var two, one string
	for _, sc := range scenes {
		switch sc.Title {
		case "Scene Two: The Sequel":
			two = sc.ID
		case "Scene One":
			one = sc.ID
		}
	}
	title := "Scene Two Renamed"
	if err := srv.UpdateScene(ctx, two, server.SceneUpdate{Title: &title}); err != nil {
		t.Fatal(err)
	}
	args := []string{"-c", cfg, "replan", "--performer", "Rig Woman", "--studio", "Rig Network"}
	if fromList {
		args = args[:3]
	}
	if out, err := run(t, args...); err != nil || !strings.Contains(out, "1 of 4 files would be renamed") {
		t.Fatalf("%v replan dry run: %v\n%s", pair, err, out)
	}
	if out, err := run(t, append(args, "--commit")...); err != nil || !strings.Contains(out, "renamed 1 file") {
		t.Fatalf("%v replan: %v\n%s", pair, err, out)
	}
	if got := destinationPaths(t, pair[1]); !slices.Contains(got, "/media/videos/Rig Solo/_undated/Rig Woman - Scene Two Renamed.mp4") {
		t.Errorf("%v: after the replan: %v", pair, got)
	}
	if out, err := run(t, "-c", cfg, "unmatch", one); err != nil || !strings.Contains(out, "dry run") {
		t.Errorf("%v unmatch dry run: %v\n%s", pair, err, out)
	}
	out, err := run(t, "-c", cfg, "unmatch", "--commit", one)
	if err != nil || !strings.Contains(out, "performer Rig Other") || !strings.Contains(out, "tag "+rigTag) || strings.Contains(out, "studio") {
		t.Errorf("%v unmatch: %v\n%s", pair, err, out)
	}
}
