package stash

import (
	"context"
	"fmt"
	"strings"

	stashgo "github.com/Anastylosis/stash-go"

	"github.com/Anastylosis/Apograph/internal/server"
)

// ScenesLasting gives the whole library: a few hundred scenes come in one
// request, so asking for each duration would be slower.
func (s *Server) ScenesLasting(ctx context.Context, _ []float64, _ float64) ([]server.Scene, error) {
	return s.AllScenes(ctx)
}

func (s *Server) AllScenes(ctx context.Context) ([]server.Scene, error) {
	return s.scenes(ctx, nil)
}

func (s *Server) Generate(ctx context.Context, sceneIDs []string) error {
	if len(sceneIDs) == 0 {
		return nil
	}
	id, err := s.c.MetadataGenerate(ctx, stashgo.GenerateOptions{
		Covers: true, Sprites: true, Previews: true, Phashes: true, SceneIDs: sceneIDs,
	})
	if err != nil {
		return err
	}
	return s.wait(ctx, id)
}

// PreviewFiles are the scene preview and the scrubber sprite with its
// VTT, as Stash names them when it names generated files by oshash.
func (s *Server) PreviewFiles(ctx context.Context, f server.File) ([]string, error) {
	s.namingOnce.Do(func() {
		var cfg map[string]any
		cfg, s.namingErr = s.c.Configuration(ctx)
		if general, ok := cfg["general"].(map[string]any); ok {
			s.naming, _ = general["videoFileNamingAlgorithm"].(string)
		}
	})
	if s.namingErr != nil {
		return nil, s.namingErr
	}
	if s.naming != "OSHASH" || f.Oshash == "" {
		return nil, nil
	}
	h := f.Oshash
	return []string{"screenshots/" + h + ".mp4", "vtt/" + h + "_sprite.jpg", "vtt/" + h + "_thumbs.vtt"}, nil
}

func (s *Server) Studios(ctx context.Context) ([]server.StudioNode, error) {
	all, err := s.c.FindAllStudios(ctx, stashgo.StudioFilter{}, nil)
	if err != nil {
		return nil, err
	}
	out := make([]server.StudioNode, 0, len(all))
	for _, st := range all {
		n := server.StudioNode{
			ID: st.ID, Name: st.Name,
			Used: st.SceneCount+st.ImageCount+st.GalleryCount+st.GroupCount > 0,
		}
		if st.ParentStudio != nil {
			n.ParentID = st.ParentStudio.ID
		}
		out = append(out, n)
	}
	return out, nil
}

func (s *Server) SetStudioParent(ctx context.Context, id, parentID string) error {
	if parentID == "" {
		return s.c.ClearStudioFields(ctx, id, "parent_id")
	}
	return s.c.UpdateStudio(ctx, stashgo.StudioUpdate{ID: id, ParentID: &parentID})
}

func (s *Server) DeleteStudio(ctx context.Context, id string) error {
	return s.c.DeleteStudio(ctx, id)
}

func (s *Server) TagGalleries(ctx context.Context, dir, performer, studio string) (int, int, error) {
	prefix := strings.TrimSuffix(dir, "/") + "/"
	galleries, err := s.c.FindAllGalleries(ctx, stashgo.GalleryFilter{PathContains: prefix}, nil)
	if err != nil {
		return 0, 0, err
	}
	images, err := s.c.FindAllImages(ctx, stashgo.ImageFilter{PathContains: prefix}, nil)
	if err != nil {
		return 0, 0, err
	}
	// PathContains matches anywhere in the path; keep what is under dir.
	var gids, iids []string
	for _, g := range galleries {
		if under(prefix, g.Files) || (g.Folder != nil && strings.HasPrefix(g.Folder.Path+"/", prefix)) {
			gids = append(gids, g.ID)
		}
	}
	for _, im := range images {
		if under(prefix, im.Files) {
			iids = append(iids, im.ID)
		}
	}
	tagged := false
	if performer != "" {
		pid, found, err := s.c.FindPerformerIDByName(ctx, performer)
		if err != nil {
			return 0, 0, err
		}
		if found {
			if err := s.addPerformer(ctx, pid, gids, iids); err != nil {
				return 0, 0, err
			}
			tagged = true
		}
	}
	if studio != "" {
		sid, found, err := s.c.FindStudioIDByName(ctx, studio)
		if err != nil {
			return 0, 0, err
		}
		if found {
			if err := s.setStudio(ctx, sid, gids, iids); err != nil {
				return 0, 0, err
			}
			tagged = true
		}
	}
	if !tagged {
		// The destination has no such performer or studio yet.
		return 0, 0, nil
	}
	return len(gids), len(iids), nil
}

const tagBatch = 500

func (s *Server) addPerformer(ctx context.Context, pid string, gids, iids []string) error {
	for start := 0; start < len(gids); start += tagBatch {
		if err := s.c.AddGalleryPerformers(ctx, []string{pid}, gids[start:min(start+tagBatch, len(gids))]...); err != nil {
			return fmt.Errorf("galleries: %w", err)
		}
	}
	for start := 0; start < len(iids); start += tagBatch {
		if err := s.c.AddImagePerformers(ctx, []string{pid}, iids[start:min(start+tagBatch, len(iids))]...); err != nil {
			return fmt.Errorf("images: %w", err)
		}
	}
	return nil
}

func (s *Server) setStudio(ctx context.Context, sid string, gids, iids []string) error {
	var gu []stashgo.GalleryUpdate
	for _, id := range gids {
		gu = append(gu, stashgo.GalleryUpdate{ID: id, StudioID: &sid})
	}
	var iu []stashgo.ImageUpdate
	for _, id := range iids {
		iu = append(iu, stashgo.ImageUpdate{ID: id, StudioID: &sid})
	}
	for start := 0; start < len(gu); start += tagBatch {
		if err := s.c.UpdateGalleries(ctx, gu[start:min(start+tagBatch, len(gu))]...); err != nil {
			return fmt.Errorf("galleries: %w", err)
		}
	}
	for start := 0; start < len(iu); start += tagBatch {
		if err := s.c.UpdateImages(ctx, iu[start:min(start+tagBatch, len(iu))]...); err != nil {
			return fmt.Errorf("images: %w", err)
		}
	}
	return nil
}

func under(prefix string, fs []stashgo.File) bool {
	for _, f := range fs {
		if strings.HasPrefix(f.Path, prefix) {
			return true
		}
	}
	return false
}

func (s *Server) Libraries(ctx context.Context) ([]string, error) {
	paths, err := s.c.LibraryPaths(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range paths {
		if !p.ExcludeVideo {
			out = append(out, p.Path)
		}
	}
	return out, nil
}
