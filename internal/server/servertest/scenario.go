package servertest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/Anastylosis/Apograph/internal/server"
)

// Dir is the server folder with the scenario's files: one.mp4, two.mp4 and
// three.mkv, and the photo set Recorded One/set.zip.
const Dir = "/media/videos/recorded"

const box = "https://box.test/graphql"

// pixel is a cover: a PNG of one pixel.
var pixel = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\xcf\xc0\xf0\x1f\x00\x05\x00\x01\xff\x89\x99=\x1d\x00\x00\x00\x00IEND\xaeB`\x82")

// Scenario takes a backend through everything Apograph asks of a server,
// and returns the first thing that failed or was not as it should be. gone
// deletes a server path's file from the disk.
func Scenario(ctx context.Context, s server.Server, gone func(string) error) error {
	r := &script{ctx: ctx, s: s}
	for _, step := range []func() error{r.look, r.entities, r.pictures, r.update, r.clear, r.find, r.studios, r.jobs, r.galleries, func() error { return r.merge(gone) }, r.unmatch} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

type script struct {
	ctx context.Context
	s   server.Server
	// files are the scenario's, by name; scenes their scenes' ids.
	files                         map[string]server.File
	scenes                        map[string]string
	performer, network, solo, tag string
}

func wrong(what string, got any) error { return fmt.Errorf("%s: got %+v", what, got) }

func (r *script) look() error {
	info, err := r.s.Info(r.ctx)
	if err != nil {
		return err
	}
	if info.Version == "" || info.Problem != "" {
		return wrong("info", info)
	}
	libs, err := r.s.Libraries(r.ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(libs, "/media/videos") && !slices.Contains(libs, "/media") {
		return wrong("libraries", libs)
	}
	if _, err := r.s.StashBoxes(r.ctx); err != nil {
		return err
	}
	if err := r.s.Scan(r.ctx, []string{Dir}); err != nil {
		return err
	}
	if f, ok, err := r.s.AnyFile(r.ctx); err != nil || !ok || f.Path == "" || f.Oshash == "" {
		return errors.Join(err, wrong("any file", f))
	}
	all, err := r.s.AllScenes(r.ctx)
	if err != nil {
		return err
	}
	r.files, r.scenes = map[string]server.File{}, map[string]string{}
	for _, sc := range all {
		for _, f := range sc.Files {
			if path.Dir(f.Path) == Dir {
				r.files[path.Base(f.Path)], r.scenes[path.Base(f.Path)] = f, sc.ID
			}
		}
	}
	for _, name := range []string{"one.mp4", "two.mp4", "three.mkv"} {
		if f := r.files[name]; f.ID == "" || f.Oshash == "" || f.Size == 0 || f.Height == 0 || f.Codec == "" || f.Duration == 0 {
			return wrong(name, f)
		}
	}
	return nil
}

// same makes sure that calls meant to find one entity all find it.
func same(what string, calls ...func() (string, error)) (string, error) {
	id := ""
	for i, call := range calls {
		got, err := call()
		if err != nil {
			return "", err
		}
		if i > 0 && got != id || got == "" {
			return "", fmt.Errorf("%s: call %d gave %q, the first %q", what, i+1, got, id)
		}
		id = got
	}
	return id, nil
}

func (r *script) entities() (err error) {
	ada := &server.StashID{Endpoint: box, ID: "11111111-1111-4111-8111-111111111111"}
	if r.performer, err = same("performer",
		func() (string, error) { return r.s.EnsurePerformer(r.ctx, "Recorded One", "FEMALE", ada) },
		func() (string, error) { return r.s.EnsurePerformer(r.ctx, "Another Name", "FEMALE", ada) },
		func() (string, error) { return r.s.EnsurePerformer(r.ctx, "Recorded One", "", nil) },
	); err != nil {
		return err
	}
	if r.network, err = r.s.EnsureStudio(r.ctx, "Recorded Network", nil, ""); err != nil {
		return err
	}
	id := &server.StashID{Endpoint: box, ID: "22222222-2222-4222-8222-222222222222"}
	if r.solo, err = same("studio",
		func() (string, error) { return r.s.EnsureStudio(r.ctx, "Recorded Solo", id, "") },
		func() (string, error) { return r.s.EnsureStudio(r.ctx, "Another Name", id, r.network) },
		func() (string, error) { return r.s.EnsureStudio(r.ctx, "Recorded Solo", nil, r.network) },
	); err != nil {
		return err
	}
	r.tag, err = same("tag",
		func() (string, error) { return r.s.EnsureTag(r.ctx, "recorded tag") },
		func() (string, error) { return r.s.EnsureTag(r.ctx, "recorded tag") },
	)
	return err
}

// pictures are missing until they are set.
func (r *script) pictures() error {
	for _, of := range []struct {
		kind server.PictureOf
		id   string
	}{{server.OfPerformer, r.performer}, {server.OfStudio, r.solo}} {
		if b, err := r.s.Picture(r.ctx, of.kind, of.id); err != nil || b != nil {
			return errors.Join(err, wrong("a picture nobody set of a "+string(of.kind), len(b)))
		}
		if err := r.s.SetPicture(r.ctx, of.kind, of.id, pixel); err != nil {
			return err
		}
		if b, err := r.s.Picture(r.ctx, of.kind, of.id); err != nil || !strings.HasPrefix(http.DetectContentType(b), "image/") {
			return errors.Join(err, wrong("picture of a "+string(of.kind), len(b)))
		}
	}
	return nil
}

func ptr(s string) *string { return &s }

func (r *script) one() (server.Scene, error) {
	h := r.files["one.mp4"].Oshash
	found, err := r.s.ScenesByOshash(r.ctx, []string{h, "0123456789abcdef"})
	if err != nil {
		return server.Scene{}, err
	}
	if len(found) != 1 || found[h].ID != r.scenes["one.mp4"] {
		return server.Scene{}, wrong("scene by oshash", found)
	}
	return found[h], nil
}

func (r *script) update() error {
	id := r.scenes["one.mp4"]
	if err := r.s.UpdateScene(r.ctx, id, server.SceneUpdate{
		Title: ptr("One"), Code: ptr("RE-1"), Details: ptr("Some details."), Director: ptr("Someone"), Date: ptr("2021-05-06"),
		URLs: []string{"https://studio.test/one"}, StashIDs: []server.StashID{{Endpoint: box, ID: "33333333-3333-4333-8333-333333333333"}},
		StudioID: &r.solo, PerformerIDs: []string{r.performer}, TagIDs: []string{r.tag}, Cover: pixel,
	}); err != nil {
		return err
	}
	if err := r.s.SetPhash(r.ctx, r.files["one.mp4"].ID, "ff00ff00ff00ff01"); err != nil {
		return err
	}
	sc, err := r.one()
	if err != nil {
		return err
	}
	if sc.Title != "One" || sc.Code != "RE-1" || sc.Details != "Some details." || sc.Director != "Someone" || sc.Date != "2021-05-06" ||
		!slices.Equal(sc.URLs, []string{"https://studio.test/one"}) || !slices.Equal(sc.Tags, []string{"recorded tag"}) ||
		len(sc.StashIDs) != 1 || sc.StashIDs[0].Endpoint != box || sc.Files[0].Phash != "ff00ff00ff00ff01" {
		return wrong("updated scene", sc)
	}
	if len(sc.Performers) != 1 || sc.Performers[0].Name != "Recorded One" || sc.Performers[0].Gender != "FEMALE" || len(sc.Performers[0].StashIDs) != 1 {
		return wrong("its performers", sc.Performers)
	}
	if sc.Studio == nil || sc.Studio.Name != "Recorded Solo" || sc.Studio.Parent == nil || sc.Studio.Parent.Name != "Recorded Network" {
		return wrong("its studio", sc.Studio)
	}
	if cover, err := r.s.Cover(r.ctx, id); err != nil || len(cover) == 0 {
		return errors.Join(err, wrong("cover", cover))
	}
	return nil
}

// clear checks that a blank clears its field, and nil leaves the rest alone.
func (r *script) clear() error {
	id := r.scenes["one.mp4"]
	if err := r.s.UpdateScene(r.ctx, id, server.SceneUpdate{Details: ptr(""), Director: ptr(""), Title: ptr("One Again")}); err != nil {
		return err
	}
	sc, err := r.one()
	if err != nil {
		return err
	}
	if sc.Details != "" || sc.Director != "" || sc.Title != "One Again" || sc.Code != "RE-1" || len(sc.Performers) != 1 {
		return wrong("scene with cleared fields", sc)
	}
	return nil
}

func (r *script) find() error {
	id := r.scenes["one.mp4"]
	for what, find := range map[string]func(string) ([]server.Scene, error){
		"Recorded One":     func(n string) ([]server.Scene, error) { return r.s.ScenesByPerformer(r.ctx, n) },
		"Recorded Network": func(n string) ([]server.Scene, error) { return r.s.ScenesByStudio(r.ctx, n) },
	} {
		got, err := find(what)
		if err != nil {
			return err
		}
		if len(got) != 1 || got[0].ID != id {
			return wrong("scenes of "+what, got)
		}
		if _, err := find("Recorded Nobody"); !errors.Is(err, server.ErrNotFound) {
			return fmt.Errorf("scenes of a name the server lacks: %w", err)
		}
	}
	const sid = "33333333-3333-4333-8333-333333333333"
	byID, err := r.s.ScenesByStashID(r.ctx, []string{sid, "44444444-4444-4444-8444-444444444444"})
	if err != nil {
		return err
	}
	if len(byID) != 1 || len(byID[sid]) != 1 || byID[sid][0].ID != id {
		return wrong("scenes by stash id", byID)
	}
	lasting, err := r.s.ScenesLasting(r.ctx, []float64{r.files["one.mp4"].Duration + 0.5}, 1)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(lasting, func(sc server.Scene) bool { return sc.ID == id })
	if i < 0 || lasting[i].Files[0].Oshash == "" {
		return wrong("scenes by duration", lasting)
	}
	h := r.files["one.mp4"].Oshash
	paths, err := r.s.OshashPaths(r.ctx, []string{h, "0123456789abcdef"})
	if err != nil {
		return err
	}
	if len(paths) != 1 || !slices.Equal(paths[h], []string{Dir + "/one.mp4"}) {
		return wrong("oshash paths", paths)
	}
	return nil
}

func (r *script) node(name string) (server.StudioNode, error) {
	all, err := r.s.Studios(r.ctx)
	if err != nil {
		return server.StudioNode{}, err
	}
	for _, n := range all {
		if n.Name == name {
			return n, nil
		}
	}
	return server.StudioNode{}, nil
}

func (r *script) studios() error {
	for _, parent := range []string{"", r.network} {
		if err := r.s.SetStudioParent(r.ctx, r.solo, parent); err != nil {
			return err
		}
		if n, err := r.node("Recorded Solo"); err != nil || n.ParentID != parent || !n.Used {
			return errors.Join(err, wrong("studio with parent "+parent, n))
		}
	}
	spare, err := r.s.EnsureStudio(r.ctx, "Recorded Spare", nil, "")
	if err != nil {
		return err
	}
	if n, err := r.node("Recorded Spare"); err != nil || n.ID != spare || n.Used {
		return errors.Join(err, wrong("an unused studio", n))
	}
	if err := r.s.DeleteStudio(r.ctx, spare); err != nil {
		return err
	}
	if n, err := r.node("Recorded Spare"); err != nil || n.ID != "" {
		return errors.Join(err, wrong("a deleted studio", n))
	}
	return nil
}

func (r *script) jobs() error {
	ids := []string{r.scenes["one.mp4"]}
	// Nothing to do is no request, and no error.
	if err := errors.Join(r.s.Scan(r.ctx, nil), r.s.Generate(r.ctx, nil), r.s.Identify(r.ctx, ids, server.IdentifyOptions{})); err != nil {
		return err
	}
	video := []string{Dir + "/one.mp4"}
	if err := errors.Join(r.s.ScanVideos(r.ctx, nil, nil), r.s.AttachSubtitles(r.ctx, nil)); err != nil {
		return err
	}
	if err := r.s.ScanVideos(r.ctx, video, []string{Dir}); err != nil {
		return err
	}
	if err := r.s.AttachSubtitles(r.ctx, video); err != nil {
		return err
	}
	if err := r.s.Generate(r.ctx, ids); err != nil {
		return err
	}
	names, err := r.s.PreviewFiles(r.ctx, r.files["one.mp4"])
	if err != nil {
		return err
	}
	if _, lacks := r.s.Lacks()[server.CapPreviews]; lacks != (len(names) == 0) {
		return wrong("preview files", names)
	}
	return nil
}

func (r *script) galleries() error {
	if _, lacks := r.s.Lacks()[server.CapGalleries]; lacks {
		if _, _, err := r.s.TagGalleries(r.ctx, Dir, "Recorded One", ""); err == nil {
			return errors.New("galleries it cannot tag were tagged")
		}
		return nil
	}
	for _, want := range []struct {
		performer, studio string
		found             bool
	}{{"Recorded One", "Recorded Solo", true}, {"Recorded Nobody", "", false}} {
		g, i, err := r.s.TagGalleries(r.ctx, Dir+"/Recorded One", want.performer, want.studio)
		if err != nil {
			return err
		}
		if (g > 0) != want.found || (i > 0) != want.found {
			return wrong("galleries tagged for "+want.performer, []int{g, i})
		}
	}
	return nil
}

// merge does what a replaced file needs: the new file joins the old one's
// scene as the one it plays, then the old one is forgotten.
func (r *script) merge(gone func(string) error) error {
	into, from := r.scenes["one.mp4"], r.scenes["two.mp4"]
	if err := r.s.AbsorbScene(r.ctx, into, from, r.files["two.mp4"].ID); err != nil {
		return err
	}
	sc, err := r.one()
	if err != nil {
		return err
	}
	if len(sc.Files) != 2 || path.Base(sc.Files[0].Path) != "two.mp4" || sc.Title != "One Again" || sc.Code != "RE-1" {
		return wrong("merged scene", sc)
	}
	old := sc.Files[1]
	if err := gone(old.Path); err != nil {
		return err
	}
	if err := r.s.ForgetFiles(r.ctx, []server.File{old}); err != nil {
		return err
	}
	all, err := r.s.ScenesByPerformer(r.ctx, "Recorded One")
	if err != nil {
		return err
	}
	if len(all) != 1 || len(all[0].Files) != 1 || path.Base(all[0].Files[0].Path) != "two.mp4" {
		return wrong("scene without its old file", all)
	}
	return nil
}

func (r *script) unmatch() error {
	removed, err := r.s.Unmatch(r.ctx, r.scenes["one.mp4"])
	if err != nil {
		return err
	}
	// The photo set still has the performer and the studio, where the
	// server has galleries.
	want := "tag recorded tag"
	if _, lacks := r.s.Lacks()[server.CapGalleries]; lacks {
		want = "performer Recorded One, studio Recorded Solo, studio Recorded Network, tag recorded tag"
	}
	if got := strings.Join(removed, ", "); got != want {
		return wrong("unmatch removed", got)
	}
	if _, err := r.s.Unmatch(r.ctx, "99999999"); !errors.Is(err, server.ErrNotFound) {
		return fmt.Errorf("unmatch of a scene the server lacks: %w", err)
	}
	return nil
}
