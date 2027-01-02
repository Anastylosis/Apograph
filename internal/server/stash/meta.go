package stash

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	stashgo "github.com/Anastylosis/stash-go"

	"github.com/Anastylosis/Apograph/internal/server"
)

const sceneBatch = 50

func (s *Server) ScenesByOshash(ctx context.Context, hashes []string) (map[string]server.Scene, error) {
	out := map[string]server.Scene{}
	for start := 0; start < len(hashes); start += sceneBatch {
		chunk := hashes[start:min(start+sceneBatch, len(hashes))]
		var q strings.Builder
		vars := map[string]any{}
		q.WriteString("query(")
		for i, h := range chunk {
			if i > 0 {
				q.WriteString(", ")
			}
			fmt.Fprintf(&q, "$h%d: String!", i)
			vars[fmt.Sprintf("h%d", i)] = h
		}
		q.WriteString(") {")
		for i := range chunk {
			fmt.Fprintf(&q, " s%d: findSceneByHash(input: {oshash: $h%d}) { %s }", i, i, sceneSelection)
		}
		q.WriteString(" }")
		raw, err := s.c.Execute(ctx, q.String(), vars)
		if err != nil {
			return nil, err
		}
		var found map[string]*stashgo.Scene
		if err := json.Unmarshal(raw, &found); err != nil {
			return nil, err
		}
		for i, h := range chunk {
			if sc := found[fmt.Sprintf("s%d", i)]; sc != nil {
				out[h] = SceneFrom(*sc)
			}
		}
	}
	return out, nil
}

func (s *Server) ScenesByStashID(ctx context.Context, ids []string) (map[string][]server.Scene, error) {
	out := map[string][]server.Scene{}
	for start := 0; start < len(ids); start += sceneBatch {
		chunk := ids[start:min(start+sceneBatch, len(ids))]
		var params, fields strings.Builder
		vars := map[string]any{}
		for i, id := range chunk {
			fmt.Fprintf(&params, "$i%d: String! ", i)
			vars[fmt.Sprintf("i%d", i)] = id
			fmt.Fprintf(&fields, " s%d: findScenes(filter: {per_page: -1}, scene_filter: {stash_id_endpoint: {stash_id: $i%d, modifier: EQUALS}}) { scenes { %s } }",
				i, i, sceneSelection)
		}
		raw, err := s.c.Execute(ctx, "query("+params.String()+") {"+fields.String()+" }", vars)
		if err != nil {
			return nil, err
		}
		var found map[string]struct{ Scenes []stashgo.Scene }
		if err := json.Unmarshal(raw, &found); err != nil {
			return nil, err
		}
		for i, id := range chunk {
			for _, sc := range found[fmt.Sprintf("s%d", i)].Scenes {
				out[id] = append(out[id], SceneFrom(sc))
			}
		}
	}
	return out, nil
}

func (s *Server) AbsorbScene(ctx context.Context, into, from, fileID string) error {
	if from != into {
		if err := s.c.MergeScenes(ctx, into, []string{from}, nil, stashgo.MergeOptions{PlayHistory: true, OHistory: true}); err != nil {
			return err
		}
	}
	return s.c.SetPrimaryFile(ctx, into, fileID)
}

func (s *Server) ForgetFiles(ctx context.Context, gone []server.File) error {
	ids := make([]string, len(gone))
	for i, f := range gone {
		ids[i] = f.ID
	}
	return s.c.DestroyFiles(ctx, ids...)
}

func (s *Server) StashBoxes(ctx context.Context) ([]server.Box, error) {
	boxes, err := s.c.StashBoxConfigs(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]server.Box, len(boxes))
	for i, b := range boxes {
		out[i] = server.Box{Name: b.Name, Endpoint: b.Endpoint}
	}
	return out, nil
}

// SetOshash has nothing to do: Stash hashes every file.
func (s *Server) SetOshash(context.Context, string, string) error { return nil }

func (s *Server) SetPhash(ctx context.Context, fileID, phash string) error {
	return s.c.SetFingerprints(ctx, fileID, []stashgo.Fingerprint{{Type: "phash", Value: phash}})
}

func (s *Server) Identify(ctx context.Context, sceneIDs []string, o server.IdentifyOptions) error {
	if len(sceneIDs) == 0 || len(o.Sources) == 0 {
		return nil
	}
	var genders []string
	for _, g := range server.Genders {
		if !slices.Contains(o.ExcludeGenders, g) {
			genders = append(genders, g)
		}
	}
	options := map[string]any{
		"fieldOptions": []map[string]any{
			{"field": "performers", "strategy": "MERGE", "createMissing": true},
			{"field": "studio", "strategy": "MERGE", "createMissing": true},
			{"field": "tags", "strategy": "MERGE", "createMissing": true},
		},
		"setCoverImage":       true,
		"setOrganized":        false,
		"performerGenders":    genders,
		"skipMultipleMatches": true,
	}
	if o.SkipMultipleTag != "" {
		options["skipMultipleMatchTag"] = o.SkipMultipleTag
	}
	var sources []map[string]any
	for _, ep := range o.Sources {
		sources = append(sources, map[string]any{"source": map[string]any{"stash_box_endpoint": ep}})
	}
	raw, err := s.c.Execute(ctx, `mutation($i: IdentifyMetadataInput!) { metadataIdentify(input: $i) }`,
		map[string]any{"i": map[string]any{"sources": sources, "options": options, "sceneIDs": sceneIDs}})
	if err != nil {
		return err
	}
	var r struct {
		MetadataIdentify string `json:"metadataIdentify"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	return s.wait(ctx, r.MetadataIdentify)
}

func (s *Server) UpdateScene(ctx context.Context, id string, u server.SceneUpdate) error {
	up := stashgo.SceneUpdate{
		ID: id, Title: u.Title, Code: u.Code, Details: u.Details, Director: u.Director, Date: u.Date,
		URLs: u.URLs, StudioID: u.StudioID, PerformerIDs: u.PerformerIDs, TagIDs: u.TagIDs,
	}
	if u.StashIDs != nil {
		up.StashIDs = []stashgo.StashID{}
		for _, sid := range u.StashIDs {
			up.StashIDs = append(up.StashIDs, stashgo.StashID{Endpoint: sid.Endpoint, ID: sid.ID})
		}
	}
	if len(u.Cover) > 0 {
		cover := dataURI(u.Cover)
		up.CoverImage = &cover
	}
	// An empty value is a clear in Stash's input, but not through the
	// update: clear those fields first.
	var blanks []string
	for name, v := range map[string]*string{"title": u.Title, "code": u.Code, "details": u.Details, "director": u.Director, "date": u.Date} {
		if v != nil && *v == "" {
			blanks = append(blanks, name)
		}
	}
	if len(blanks) > 0 {
		slices.Sort(blanks)
		if err := s.c.ClearSceneFields(ctx, id, blanks...); err != nil {
			return err
		}
	}
	return s.c.UpdateScene(ctx, up)
}

// byStashID finds a performer or studio carrying this stash-box id.
func (s *Server) byStashID(ctx context.Context, kind string, id *server.StashID) (string, bool, error) {
	if id == nil || id.ID == "" {
		return "", false, nil
	}
	q := fmt.Sprintf(`query($e: String!, $s: String!) { find%[1]ss(%[2]s_filter: { stash_id_endpoint: { endpoint: $e, stash_id: $s, modifier: EQUALS } }) { %[2]ss { id } } }`,
		strings.ToUpper(kind[:1])+kind[1:], kind)
	raw, err := s.c.Execute(ctx, q, map[string]any{"e": id.Endpoint, "s": id.ID})
	if err != nil {
		return "", false, err
	}
	var r map[string]map[string][]struct{ ID string }
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", false, err
	}
	for _, list := range r {
		for _, items := range list {
			if len(items) > 0 {
				return items[0].ID, true, nil
			}
		}
	}
	return "", false, nil
}

func ids(id *server.StashID) []stashgo.StashID {
	if id == nil || id.ID == "" {
		return nil
	}
	return []stashgo.StashID{{Endpoint: id.Endpoint, ID: id.ID}}
}

func (s *Server) EnsurePerformer(ctx context.Context, name, gender string, id *server.StashID) (string, error) {
	if pid, ok, err := s.byStashID(ctx, "performer", id); err != nil || ok {
		return pid, err
	}
	if pid, ok, err := s.c.FindPerformerIDByName(ctx, name); err != nil || ok {
		return pid, err
	}
	return s.c.CreatePerformerFrom(ctx, stashgo.PerformerInput{Name: name, Gender: gender, StashIDs: ids(id)})
}

func (s *Server) EnsureStudio(ctx context.Context, name string, id *server.StashID, parentID string) (string, error) {
	sid, ok, err := s.byStashID(ctx, "studio", id)
	if err == nil && !ok {
		sid, ok, err = s.c.FindStudioIDByName(ctx, name)
	}
	if err != nil {
		return "", err
	}
	if !ok {
		return s.c.CreateStudioFrom(ctx, stashgo.StudioInput{Name: name, StashIDs: ids(id), ParentID: parentID})
	}
	if parentID != "" {
		st, found, err := s.c.FindStudio(ctx, sid)
		if err != nil {
			return "", err
		}
		if found && st.ParentStudio == nil && sid != parentID {
			return sid, s.c.UpdateStudio(ctx, stashgo.StudioUpdate{ID: sid, ParentID: &parentID})
		}
	}
	return sid, nil
}

// Picture leaves out the drawing Stash shows for one without a picture: its
// address says default=true.
func (s *Server) Picture(ctx context.Context, k server.PictureOf, id string) ([]byte, error) {
	at := ""
	switch k {
	case server.OfPerformer:
		p, found, err := s.c.FindPerformer(ctx, id)
		if err != nil || !found {
			return nil, err
		}
		at = p.ImagePath
	case server.OfStudio:
		st, found, err := s.c.FindStudio(ctx, id)
		if err != nil || !found {
			return nil, err
		}
		at = st.ImagePath
	}
	if at == "" || strings.Contains(at, "default=true") {
		return nil, nil
	}
	var buf bytes.Buffer
	if _, _, err := s.c.Fetch(ctx, at, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s *Server) SetPicture(ctx context.Context, k server.PictureOf, id string, picture []byte) error {
	data := dataURI(picture)
	if k == server.OfStudio {
		return s.c.UpdateStudio(ctx, stashgo.StudioUpdate{ID: id, Image: &data})
	}
	return s.c.UpdatePerformer(ctx, stashgo.PerformerUpdate{ID: id, Image: &data})
}

func (s *Server) FillPerformer(context.Context, string, server.StashID) error { return nil }

func dataURI(b []byte) string {
	return "data:" + http.DetectContentType(b) + ";base64," + base64.StdEncoding.EncodeToString(b)
}

func (s *Server) EnsureTag(ctx context.Context, name string) (string, error) {
	return s.c.EnsureTag(ctx, name)
}

func (s *Server) Cover(ctx context.Context, sceneID string) ([]byte, error) {
	sc, found, err := s.c.FindScene(ctx, sceneID)
	if err != nil || !found || sc.Paths.Screenshot == "" {
		return nil, err
	}
	var buf bytes.Buffer
	if _, _, err := s.c.Fetch(ctx, sc.Paths.Screenshot, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s *Server) SceneByID(ctx context.Context, id string) (server.Scene, error) {
	raw, err := s.c.Execute(ctx, "query($id: ID!) { findScene(id: $id) { "+sceneSelection+" } }", map[string]any{"id": id})
	if err != nil {
		return server.Scene{}, err
	}
	var found struct {
		FindScene *stashgo.Scene `json:"findScene"`
	}
	if err := json.Unmarshal(raw, &found); err != nil {
		return server.Scene{}, err
	}
	if found.FindScene == nil {
		return server.Scene{}, fmt.Errorf("scene %s: %w", id, server.ErrNotFound)
	}
	return SceneFrom(*found.FindScene), nil
}

func (s *Server) Unmatch(ctx context.Context, sceneID string) ([]string, error) {
	sc, found, err := s.c.FindScene(ctx, sceneID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("scene %s: %w", sceneID, server.ErrNotFound)
	}
	if err := s.c.ClearSceneFields(ctx, sceneID, "title", "code", "details", "director", "date", "urls",
		"studio_id", "performer_ids", "tag_ids", "stash_ids"); err != nil {
		return nil, err
	}
	var removed []string
	for _, p := range sc.Performers {
		full, ok, err := s.c.FindPerformer(ctx, p.ID)
		if err != nil {
			return removed, err
		}
		if ok && full.SceneCount+full.ImageCount+full.GalleryCount+full.GroupCount == 0 {
			if err := s.c.DeletePerformers(ctx, p.ID); err != nil {
				return removed, err
			}
			removed = append(removed, "performer "+p.Name)
		}
	}
	for st := sc.Studio; st != nil; {
		full, ok, err := s.c.FindStudio(ctx, st.ID)
		if err != nil {
			return removed, err
		}
		if !ok || full.SceneCount+full.ImageCount+full.GalleryCount+full.GroupCount > 0 || len(full.ChildStudios) > 0 {
			break
		}
		if err := s.c.DeleteStudios(ctx, st.ID); err != nil {
			return removed, err
		}
		removed = append(removed, "studio "+full.Name)
		st = full.ParentStudio
	}
	for _, t := range sc.Tags {
		full, ok, err := s.c.FindTag(ctx, t.ID)
		if err != nil {
			return removed, err
		}
		if ok && full.SceneCount+full.SceneMarkerCount+full.ImageCount+full.GalleryCount+full.PerformerCount+
			full.StudioCount+full.GroupCount+full.ChildCount == 0 {
			if err := s.c.DeleteTags(ctx, t.ID); err != nil {
				return removed, err
			}
			removed = append(removed, "tag "+t.Name)
		}
	}
	return removed, nil
}
