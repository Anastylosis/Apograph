package cove

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"time"

	covego "github.com/Anastylosis/cove-go"

	"github.com/Anastylosis/Apograph/internal/server"
)

var coveGender = map[string]covego.Gender{
	"FEMALE": covego.GenderFemale, "MALE": covego.GenderMale,
	"TRANSGENDER_FEMALE": covego.GenderTransgenderFemale, "TRANSGENDER_MALE": covego.GenderTransgenderMale,
	"INTERSEX": covego.GenderIntersex, "NON_BINARY": covego.GenderNonBinary,
}

func atoi(id string) (int, error) {
	n, err := strconv.Atoi(id)
	if err != nil {
		return 0, fmt.Errorf("cove: %q is not an id", id)
	}
	return n, nil
}

func atois(ids []string) ([]int, error) {
	if ids == nil {
		return nil, nil
	}
	out := []int{}
	for _, id := range ids {
		n, err := atoi(id)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func (s *Server) ScenesByOshash(ctx context.Context, hashes []string) (map[string]server.Scene, error) {
	ids := make([]int, len(hashes))
	err := parallel(ctx, len(hashes), func(ctx context.Context, i int) error {
		vs, err := s.c.FindVideosByFingerprint(ctx, "oshash", hashes[i])
		if len(vs) > 0 {
			ids[i] = vs[0].ID
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	var want []int
	for _, id := range ids {
		if id != 0 && !slices.Contains(want, id) {
			want = append(want, id)
		}
	}
	scenes, err := s.details(ctx, want)
	if err != nil {
		return nil, err
	}
	byID := map[string]server.Scene{}
	for _, sc := range scenes {
		byID[sc.ID] = sc
	}
	out := map[string]server.Scene{}
	for i, h := range hashes {
		if ids[i] != 0 {
			out[h] = byID[strconv.Itoa(ids[i])]
		}
	}
	return out, nil
}

// ScenesByStashID asks by the id's value: Cove's remoteIdCriterion is about
// the endpoint.
func (s *Server) ScenesByStashID(ctx context.Context, ids []string) (map[string][]server.Scene, error) {
	found := make([][]int, len(ids))
	err := parallel(ctx, len(ids), func(ctx context.Context, i int) error {
		vs, err := s.c.FindAllVideos(ctx, covego.VideoFilter{Criteria: map[string]any{
			"remoteIdValueCriterion": map[string]any{"value": ids[i], "modifier": "equals"},
		}}, nil)
		for _, v := range vs {
			found[i] = append(found[i], v.ID)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	var want []int
	for _, vs := range found {
		for _, id := range vs {
			if !slices.Contains(want, id) {
				want = append(want, id)
			}
		}
	}
	if len(want) == 0 {
		return nil, nil
	}
	scenes, err := s.details(ctx, want)
	if err != nil {
		return nil, err
	}
	out := map[string][]server.Scene{}
	for i, id := range ids {
		for _, v := range found[i] {
			out[id] = append(out[id], scenes[slices.Index(want, v)])
		}
	}
	return out, nil
}

func (s *Server) AbsorbScene(ctx context.Context, into, from, fileID string) error {
	target, err := atoi(into)
	if err != nil {
		return err
	}
	source, err := atoi(from)
	if err != nil {
		return err
	}
	file, err := atoi(fileID)
	if err != nil {
		return err
	}
	from1, err := s.c.GetVideo(ctx, source)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(from1.Files, func(f covego.VideoFile) bool { return f.ID == file })
	if i < 0 {
		return fmt.Errorf("cove: video %d has no file %d", source, file)
	}
	path := from1.Files[i].Path
	if source != target {
		// Unless told otherwise Cove fills the target's blanks only.
		if _, err := s.c.MergeVideos(ctx, target, []int{source}, covego.MergeOptions{FileHandling: covego.MergeAttach}); err != nil {
			return err
		}
	}
	v, err := s.c.GetVideo(ctx, target)
	if err != nil {
		return err
	}
	// The merge may give the file another id; its path stays.
	if i = slices.IndexFunc(v.Files, func(f covego.VideoFile) bool { return f.Path == path }); i < 0 {
		return fmt.Errorf("cove: video %d did not get %s", target, path)
	}
	file = v.Files[i].ID
	if v.PrimaryFileID == nil || *v.PrimaryFileID == file {
		return nil
	}
	return s.c.SetPrimaryFile(ctx, target, file, *v.PrimaryFileID)
}

// ForgetFiles cleans the folders the files were in: Cove's own file
// deletion also deletes from disk.
func (s *Server) ForgetFiles(ctx context.Context, gone []server.File) error {
	if len(gone) == 0 {
		return nil
	}
	var paths []string
	for _, f := range gone {
		if !slices.Contains(paths, f.Path) {
			paths = append(paths, f.Path)
		}
	}
	id, err := s.c.StartClean(ctx, covego.CleanOptions{Paths: paths})
	if err != nil {
		return err
	}
	_, err = s.wait(ctx, id, time.Second)
	return err
}

func (s *Server) StashBoxes(ctx context.Context) ([]server.Box, error) {
	ms, err := s.c.MetadataServers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]server.Box, len(ms))
	for i, m := range ms {
		out[i] = server.Box{Name: m.Name, Endpoint: m.Endpoint}
	}
	return out, nil
}

func (s *Server) SetPhash(ctx context.Context, fileID, phash string) error {
	id, err := atoi(fileID)
	if err != nil {
		return err
	}
	_, err = s.c.SetFingerprints(ctx, id, []covego.Fingerprint{{Type: "phash", Value: phash}})
	return err
}

// SetOshash is for files under 64 KiB, which Cove does not hash.
func (s *Server) SetOshash(ctx context.Context, path, oshash string) error {
	v, err := s.c.FindVideoByPath(ctx, path)
	if err != nil {
		return err
	}
	for _, f := range v.Files {
		if f.Path == path && f.Fingerprint("oshash") == "" {
			_, err = s.c.SetFingerprints(ctx, f.ID, []covego.Fingerprint{{Type: "oshash", Value: oshash}})
			return err
		}
	}
	return nil
}

func ptr[T any](v T) *T { return &v }

// Identify uses Cove's own identify job, with the metadata servers Cove is
// set up with; Cove has no tag for skipped multiple matches.
func (s *Server) Identify(ctx context.Context, sceneIDs []string, o server.IdentifyOptions) error {
	if len(sceneIDs) == 0 || len(o.Sources) == 0 {
		return nil
	}
	ids, err := atois(sceneIDs)
	if err != nil {
		return err
	}
	var genders []string
	for _, g := range server.Genders {
		if !slices.Contains(o.ExcludeGenders, g) {
			genders = append(genders, string(coveGender[g]))
		}
	}
	job, err := s.c.StartIdentify(ctx, covego.IdentifyOptions{
		VideoIDs: ids, Sources: o.Sources,
		SetCoverImage: ptr(true), SetTags: ptr(true), SetPerformers: ptr(true), SetStudio: ptr(true),
		CreateTags: ptr(true), CreatePerformers: ptr(true), CreateStudios: ptr(true),
		MarkOrganized: ptr(false), SkipMultipleMatches: ptr(true), PerformerGenders: genders,
	})
	if err != nil {
		return err
	}
	_, err = s.wait(ctx, job, time.Second)
	return err
}

func (s *Server) UpdateScene(ctx context.Context, id string, u server.SceneUpdate) error {
	vid, err := atoi(id)
	if err != nil {
		return err
	}
	var up covego.VideoUpdate
	var blanks []covego.VideoField
	for _, f := range []struct {
		v     *string
		dst   **string
		field covego.VideoField
	}{
		{u.Title, &up.Title, covego.FieldTitle}, {u.Code, &up.Code, covego.FieldCode},
		{u.Details, &up.Details, covego.FieldDetails}, {u.Director, &up.Director, covego.FieldDirector},
		{u.Date, &up.Date, covego.FieldDate},
	} {
		switch {
		case f.v == nil:
		case *f.v == "":
			blanks = append(blanks, f.field)
		default:
			*f.dst = f.v
		}
	}
	if u.StudioID != nil {
		if *u.StudioID == "" {
			blanks = append(blanks, covego.FieldStudio)
		} else {
			n, err := atoi(*u.StudioID)
			if err != nil {
				return err
			}
			up.StudioID = &n
		}
	}
	if u.URLs != nil {
		up.URLs = append([]string{}, u.URLs...)
	}
	if up.PerformerIDs, err = atois(u.PerformerIDs); err != nil {
		return err
	}
	if up.TagIDs, err = atois(u.TagIDs); err != nil {
		return err
	}
	if u.StashIDs != nil {
		up.RemoteIDs = []covego.RemoteID{}
		for _, sid := range u.StashIDs {
			up.RemoteIDs = append(up.RemoteIDs, covego.RemoteID{Endpoint: sid.Endpoint, RemoteID: sid.ID})
		}
	}
	if len(blanks) > 0 {
		if _, err := s.c.ClearVideoFields(ctx, vid, blanks...); err != nil {
			return err
		}
	}
	if !reflect.ValueOf(up).IsZero() {
		if _, err := s.c.UpdateVideo(ctx, vid, up); err != nil {
			return err
		}
	}
	if len(u.Cover) > 0 {
		return s.c.SetEntityImage(ctx, covego.KindVideo, vid, bytes.NewReader(u.Cover), http.DetectContentType(u.Cover))
	}
	return nil
}

func hasRemote(rs []covego.RemoteID, id *server.StashID) bool {
	for _, r := range rs {
		if r.Endpoint == id.Endpoint && r.RemoteID == id.ID {
			return true
		}
	}
	return false
}

func remotes(id *server.StashID) []covego.RemoteID {
	if id == nil || id.ID == "" {
		return nil
	}
	return []covego.RemoteID{{Endpoint: id.Endpoint, RemoteID: id.ID}}
}

func (s *Server) EnsurePerformer(ctx context.Context, name, gender string, id *server.StashID) (string, error) {
	if id != nil && id.ID != "" {
		all, err := s.c.FindAllPerformers(ctx, covego.PerformerFilter{})
		if err != nil {
			return "", err
		}
		for _, p := range all {
			if hasRemote(p.RemoteIDs, id) {
				return strconv.Itoa(p.ID), nil
			}
		}
	}
	p, err := s.c.FindPerformerByName(ctx, name)
	if errors.Is(err, covego.ErrNotFound) {
		p, err = s.c.CreatePerformer(ctx, covego.PerformerCreate{Name: name, Gender: coveGender[gender], RemoteIDs: remotes(id)})
	}
	if err != nil {
		return "", err
	}
	return strconv.Itoa(p.ID), nil
}

var coveKinds = map[server.PictureOf]covego.Kind{server.OfPerformer: covego.KindPerformer, server.OfStudio: covego.KindStudio}

func (s *Server) Picture(ctx context.Context, k server.PictureOf, id string) ([]byte, error) {
	n, err := atoi(id)
	if err != nil {
		return nil, err
	}
	b, _, err := s.c.EntityImage(ctx, coveKinds[k], n, 0)
	if errors.Is(err, covego.ErrNotFound) {
		return nil, nil
	}
	return b, err
}

func (s *Server) SetPicture(ctx context.Context, k server.PictureOf, id string, picture []byte) error {
	n, err := atoi(id)
	if err != nil {
		return err
	}
	return s.c.SetEntityImage(ctx, coveKinds[k], n, bytes.NewReader(picture), http.DetectContentType(picture))
}

func (s *Server) FillPerformer(ctx context.Context, id string, entry server.StashID) error {
	n, err := atoi(id)
	if err != nil {
		return err
	}
	_, err = s.c.ImportPerformerFromMetadataServer(ctx, n, covego.PerformerImport{Endpoint: entry.Endpoint, RemoteID: entry.ID})
	return err
}

func (s *Server) EnsureStudio(ctx context.Context, name string, id *server.StashID, parentID string) (string, error) {
	parent := 0
	if parentID != "" {
		var err error
		if parent, err = atoi(parentID); err != nil {
			return "", err
		}
	}
	var found *covego.Studio
	if id != nil && id.ID != "" {
		all, err := s.c.FindAllStudios(ctx, covego.StudioFilter{})
		if err != nil {
			return "", err
		}
		for i := range all {
			if hasRemote(all[i].RemoteIDs, id) {
				found = &all[i]
				break
			}
		}
	}
	if found == nil {
		st, err := s.c.FindStudioByName(ctx, name)
		switch {
		case errors.Is(err, covego.ErrNotFound):
			st, err = s.c.CreateStudio(ctx, covego.StudioCreate{Name: name, RemoteIDs: remotes(id), ParentID: parent})
			if err != nil {
				return "", err
			}
			return strconv.Itoa(st.ID), nil
		case err != nil:
			return "", err
		}
		found = st
	}
	if parent != 0 && found.ParentID == nil && found.ID != parent {
		if _, err := s.c.UpdateStudio(ctx, found.ID, covego.StudioUpdate{ParentID: &parent}); err != nil {
			return "", err
		}
	}
	return strconv.Itoa(found.ID), nil
}

func (s *Server) EnsureTag(ctx context.Context, name string) (string, error) {
	t, err := s.c.FindTagByName(ctx, name)
	if errors.Is(err, covego.ErrNotFound) {
		t, err = s.c.FindTagByAlias(ctx, name)
	}
	if errors.Is(err, covego.ErrNotFound) {
		t, err = s.c.CreateTag(ctx, covego.TagCreate{Name: name})
	}
	if err != nil {
		return "", err
	}
	return strconv.Itoa(t.ID), nil
}

func (s *Server) Cover(ctx context.Context, sceneID string) ([]byte, error) {
	id, err := atoi(sceneID)
	if err != nil {
		return nil, err
	}
	b, _, err := s.c.EntityImage(ctx, covego.KindVideo, id, 0)
	if errors.Is(err, covego.ErrNotFound) {
		return nil, nil
	}
	return b, err
}

func (s *Server) SceneByID(ctx context.Context, id string) (server.Scene, error) {
	n, err := atoi(id)
	if err != nil {
		return server.Scene{}, err
	}
	v, err := s.c.GetVideo(ctx, n)
	if errors.Is(err, covego.ErrNotFound) {
		return server.Scene{}, fmt.Errorf("scene %s: %w", id, server.ErrNotFound)
	}
	if err != nil {
		return server.Scene{}, err
	}
	cat, err := s.catalog(ctx)
	if err != nil {
		return server.Scene{}, err
	}
	return cat.scene(v), nil
}

func (s *Server) Unmatch(ctx context.Context, sceneID string) ([]string, error) {
	id, err := atoi(sceneID)
	if err != nil {
		return nil, err
	}
	v, err := s.c.GetVideo(ctx, id)
	if errors.Is(err, covego.ErrNotFound) {
		return nil, fmt.Errorf("scene %s: %w", sceneID, server.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	if _, err := s.c.ClearVideoFields(ctx, id, covego.FieldTitle, covego.FieldCode, covego.FieldDetails,
		covego.FieldDirector, covego.FieldDate, covego.FieldStudio); err != nil {
		return nil, err
	}
	if _, err := s.c.UpdateVideo(ctx, id, covego.VideoUpdate{
		URLs: []string{}, PerformerIDs: []int{}, TagIDs: []int{}, RemoteIDs: []covego.RemoteID{},
	}); err != nil {
		return nil, err
	}
	var removed []string
	del := func(job string, err error, what string) error {
		if err != nil {
			return err
		}
		if _, err := s.wait(ctx, job, 500*time.Millisecond); err != nil {
			return err
		}
		removed = append(removed, what)
		return nil
	}
	for _, p := range v.Performers {
		full, err := s.c.GetPerformer(ctx, p.ID)
		if err != nil {
			return removed, err
		}
		if full.VideoCount+full.ImageCount+full.GalleryCount+full.GroupCount+full.AudioCount+full.TextCount == 0 {
			job, err := s.c.DeletePerformers(ctx, []int{p.ID})
			if err := del(job, err, "performer "+p.Name); err != nil {
				return removed, err
			}
		}
	}
	for sid := v.StudioID; sid != nil; {
		st, err := s.c.GetStudio(ctx, *sid)
		if err != nil {
			return removed, err
		}
		if st.VideoCount+st.ImageCount+st.GalleryCount+st.GroupCount+st.AudioCount+st.TextCount > 0 || st.ChildStudioCount > 0 {
			break
		}
		job, err := s.c.DeleteStudios(ctx, []int{st.ID})
		if err := del(job, err, "studio "+st.Name); err != nil {
			return removed, err
		}
		sid = st.ParentID
	}
	for _, t := range v.Tags {
		full, err := s.c.GetTag(ctx, t.ID)
		if err != nil {
			return removed, err
		}
		if full.VideoCount+full.PerformerCount+full.StudioCount+full.ImageCount+full.GalleryCount+full.GroupCount+
			full.AudioCount+full.TextCount+full.SegmentCount == 0 {
			job, err := s.c.DeleteTags(ctx, []int{t.ID})
			if err := del(job, err, "tag "+t.Name); err != nil {
				return removed, err
			}
		}
	}
	return removed, nil
}
