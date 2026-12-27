//go:build integration

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	covego "github.com/Anastylosis/cove-go"
	stashgo "github.com/Anastylosis/stash-go"
)

// The rig's source library, named the same way on its Stash and its Cove.
type rigScene struct {
	file, title, date, code, studio string
	performers                      []string
}

var rigScenes = []rigScene{
	{"Studio One/scene one.mp4", "Scene One", "2021-05-06", "RS-101", "Rig Solo", []string{"Rig Woman", "Rig Man", "Rig Other"}},
	{"Studio One/Scene Two (2021).mp4", "Scene Two: The Sequel", "", "", "Rig Solo", []string{"Rig Woman"}},
	{"loose/it's a clip & more.mp4", "", "", "", "", []string{"Rig Woman"}},
	{"loose/deep folder/mandel.mkv", "Mandel", "", "", "", []string{"Rig Woman"}},
	{"Brand/same scene 720.mp4", "Same Scene", "2020-01-02", "", "Rig Sub", []string{"Rig Woman"}},
	{"Brand/same scene 360.mp4", "Same Scene", "2020-01-02", "", "Rig Sub", []string{"Rig Woman"}},
}

var rigGenders = map[string][2]string{
	"Rig Woman": {"FEMALE", string(covego.GenderFemale)},
	"Rig Man":   {"MALE", string(covego.GenderMale)},
	"Rig Other": {"NON_BINARY", string(covego.GenderNonBinary)},
}

const rigMedia = "/media/Videos/"

// rigBox is a stash-box no rig server is set up with: the ids only travel.
const rigBox = "https://stashbox.rig.test/graphql"

// The first scene carries stash-box ids and a tag, so a run copies its
// metadata; the others have none, so a run fills them.
var rigIDs = map[string]string{"scene": "rig-scene-1", "Rig Solo": "rig-studio-1", "Rig Woman": "rig-performer-1"}

const rigTag = "Rig Tag"

var rigWant = map[string]string{
	"Rig Solo/2021/2021-05-06 - Rig Woman, Rig Other - Scene One [RS-101].mp4": "code",
	"Rig Solo/_undated/Rig Woman - Scene Two - The Sequel.mp4":                 "undated",
	"Rig Woman/_unidentified/Videos/loose/it's a clip & more.mp4":              "unidentified:no-studio/title",
	"Rig Woman/_unidentified/Videos/loose/deep folder/mandel.mkv":              "unidentified:no-studio",
	"Rig Network/Rig Sub/2020/2020-01-02 - Rig Woman - Same Scene [720p].mp4":  "collision",
	"Rig Network/Rig Sub/2020/2020-01-02 - Rig Woman - Same Scene [360p].mp4":  "collision",
}

func ptr[T any](v T) *T { return &v }

func seedStash(ctx context.Context, c *stashgo.Client) error {
	studio := func(name, parent string) (string, error) {
		id, found, err := c.FindStudioIDByName(ctx, name)
		if err != nil || !found {
			if id, err = c.CreateStudio(ctx, name); err != nil {
				return "", err
			}
		}
		u := stashgo.StudioUpdate{ID: id}
		if parent != "" {
			pid, err := c.EnsureStudio(ctx, parent)
			if err != nil {
				return "", err
			}
			u.ParentID = &pid
		}
		if sid, ok := rigIDs[name]; ok {
			u.StashIDs = []stashgo.StashID{{Endpoint: rigBox, ID: sid}}
		}
		return id, c.UpdateStudio(ctx, u)
	}
	studios := map[string]string{}
	// Rig Holding is not a brand: flatten unlinks it on the destination.
	for name, parent := range map[string]string{"Rig Solo": "Rig Holding", "Rig Sub": "Rig Network"} {
		id, err := studio(name, parent)
		if err != nil {
			return err
		}
		studios[name] = id
	}
	performers := map[string]string{}
	for name, g := range rigGenders {
		id, found, err := c.FindPerformerIDByName(ctx, name)
		if err == nil && !found {
			id, err = c.CreatePerformerFrom(ctx, stashgo.PerformerInput{Name: name, Gender: g[0]})
		}
		if err != nil {
			return err
		}
		if sid, ok := rigIDs[name]; ok {
			if err := c.UpdatePerformer(ctx, stashgo.PerformerUpdate{ID: id, StashIDs: []stashgo.StashID{{Endpoint: rigBox, ID: sid}}}); err != nil {
				return err
			}
		}
		performers[name] = id
	}
	tag, err := c.EnsureTag(ctx, rigTag)
	if err != nil {
		return err
	}
	for i, s := range rigScenes {
		scenes, _, err := c.FindScenesByPathRegex(ctx, regexp.QuoteMeta(rigMedia+s.file)+"$", 1, 2)
		if err != nil {
			return err
		}
		if len(scenes) != 1 {
			return fmt.Errorf("stash: %d scenes for %s", len(scenes), s.file)
		}
		u := stashgo.SceneUpdate{ID: scenes[0].ID, Title: ptr(s.title), Code: ptr(s.code), PerformerIDs: []string{}}
		if s.date != "" {
			u.Date = ptr(s.date)
		}
		if s.studio != "" {
			u.StudioID = ptr(studios[s.studio])
		}
		for _, p := range s.performers {
			u.PerformerIDs = append(u.PerformerIDs, performers[p])
		}
		if i == 0 {
			u.StashIDs = []stashgo.StashID{{Endpoint: rigBox, ID: rigIDs["scene"]}}
			u.TagIDs = []string{tag}
		}
		if err := c.UpdateScene(ctx, u); err != nil {
			return err
		}
	}
	// The source's previews and sprites, for the destination to copy.
	job, err := c.MetadataGenerate(ctx, stashgo.GenerateOptions{Previews: true, Sprites: true})
	if err != nil {
		return err
	}
	if err := waitStash(ctx, c, job); err != nil {
		return err
	}
	// Stash writes them for itself alone; the rig's SSH user reads them.
	return exec.CommandContext(ctx, "docker", "compose", "-f", filepath.Join(rigDev, "docker-compose.yml"),
		"exec", "-T", "stash-src", "chmod", "-R", "a+rX", "/data/generated").Run()
}

func waitStash(ctx context.Context, c *stashgo.Client, id string) error {
	for {
		job, found, err := c.FindJob(ctx, id)
		if err != nil {
			return err
		}
		if !found || job.Status == stashgo.JobFinished || job.Status == stashgo.JobFailed || job.Status == stashgo.JobCancelled {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func seedCove(ctx context.Context, c *covego.Client) error {
	studio := func(name string, parent int) (int, error) {
		st, err := c.FindStudioByName(ctx, name)
		if errors.Is(err, covego.ErrNotFound) {
			st, err = c.CreateStudio(ctx, covego.StudioCreate{Name: name, ParentID: parent})
		}
		if err != nil {
			return 0, err
		}
		return st.ID, nil
	}
	network, err := studio("Rig Network", 0)
	if err != nil {
		return err
	}
	studios := map[string]int{}
	if studios["Rig Sub"], err = studio("Rig Sub", network); err != nil {
		return err
	}
	holding, err := studio("Rig Holding", 0)
	if err != nil {
		return err
	}
	if studios["Rig Solo"], err = studio("Rig Solo", holding); err != nil {
		return err
	}
	if _, err := c.UpdateStudio(ctx, studios["Rig Solo"], covego.StudioUpdate{RemoteIDs: []covego.RemoteID{{Endpoint: rigBox, RemoteID: rigIDs["Rig Solo"]}}}); err != nil {
		return err
	}
	performers := map[string]int{}
	for name, g := range rigGenders {
		p, err := c.FindPerformerByName(ctx, name)
		if errors.Is(err, covego.ErrNotFound) {
			p, err = c.CreatePerformer(ctx, covego.PerformerCreate{Name: name, Gender: covego.Gender(g[1])})
		}
		if err != nil {
			return err
		}
		if sid, ok := rigIDs[name]; ok {
			if _, err := c.UpdatePerformer(ctx, p.ID, covego.PerformerUpdate{RemoteIDs: []covego.RemoteID{{Endpoint: rigBox, RemoteID: sid}}}); err != nil {
				return err
			}
		}
		performers[name] = p.ID
	}
	tag, err := c.FindTagByName(ctx, rigTag)
	if errors.Is(err, covego.ErrNotFound) {
		tag, err = c.CreateTag(ctx, covego.TagCreate{Name: rigTag})
	}
	if err != nil {
		return err
	}
	for i, s := range rigScenes {
		v, err := c.FindVideoByPath(ctx, rigMedia+s.file)
		if err != nil {
			return fmt.Errorf("cove: %s: %w", s.file, err)
		}
		var u covego.VideoUpdate
		if s.title != "" {
			u.Title = ptr(s.title)
		}
		if s.code != "" {
			u.Code = ptr(s.code)
		}
		if s.date != "" {
			u.Date = ptr(s.date)
		}
		if s.studio != "" {
			u.StudioID = ptr(studios[s.studio])
		}
		for _, p := range s.performers {
			u.PerformerIDs = append(u.PerformerIDs, performers[p])
		}
		if i == 0 {
			u.RemoteIDs = []covego.RemoteID{{Endpoint: rigBox, RemoteID: rigIDs["scene"]}}
			u.TagIDs = []int{tag.ID}
		}
		if _, err := c.UpdateVideo(ctx, v.ID, u); err != nil {
			return err
		}
	}
	return nil
}

func TestPlanOnBothBackends(t *testing.T) {
	if os.Getenv("STASH_SRC_URL") == "" || os.Getenv("COVE_SRC_URL") == "" {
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

	dir := t.TempDir()
	plans := map[string]string{}
	for kind, server := range map[string]string{
		"stash": fmt.Sprintf("{kind: stash, url: %q, api_key: %q}", os.Getenv("STASH_SRC_URL"), os.Getenv("STASH_SRC_API_KEY")),
		"cove":  fmt.Sprintf("{kind: cove, url: %q, username: %q, password: %q}", os.Getenv("COVE_SRC_URL"), os.Getenv("COVE_SRC_USER"), os.Getenv("COVE_SRC_PASSWORD")),
	} {
		cfg := filepath.Join(dir, kind+".yaml")
		yaml := fmt.Sprintf("source:\n  server: %s\n  paths: {/media: /srv/catchall}\nlayout:\n  dest_root: /srv/curated/videos\n  brands: [Rig Network]\njournal: %s\n",
			server, filepath.Join(dir, "journal"))
		if err := os.WriteFile(cfg, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := run(t, "-c", cfg, "plan", "--side", "source", "--performer", "Rig Woman", "--studio", "Rig Network")
		if err != nil {
			t.Fatalf("%s: %v\n%s", kind, err, out)
		}
		plans[kind] = out
	}

	// Scene ids differ between the servers; every other column must not.
	columns := func(tsv string) []string {
		var out []string
		for _, line := range strings.Split(strings.TrimSpace(tsv), "\n") {
			if strings.HasPrefix(line, "scene_id") || !strings.Contains(line, "\t") {
				continue
			}
			_, rest, _ := strings.Cut(line, "\t")
			out = append(out, rest)
		}
		return out
	}
	stash, cove := columns(plans["stash"]), columns(plans["cove"])
	if strings.Join(stash, "\n") != strings.Join(cove, "\n") {
		t.Fatalf("Stash and Cove plans differ:\n--- stash\n%s\n--- cove\n%s", strings.Join(stash, "\n"), strings.Join(cove, "\n"))
	}
	got := map[string]string{}
	for _, line := range stash {
		f := strings.Split(line, "\t")
		got[strings.TrimPrefix(f[1], "/srv/curated/videos/")] = f[2]
	}
	if len(got) != len(rigWant) {
		t.Errorf("%d rows, want %d:\n%s", len(got), len(rigWant), plans["stash"])
	}
	for dst, notes := range rigWant {
		if n, ok := got[dst]; !ok || n != notes {
			t.Errorf("%s: notes %q (present %v), want %q", dst, n, ok, notes)
		}
	}
}
