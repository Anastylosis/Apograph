package cove

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	covego "github.com/Anastylosis/cove-go"

	"github.com/Anastylosis/Apograph/internal/server"
)

// ScenesLasting picks from the listing, which has the durations, and fetches
// only those videos in full.
func (s *Server) ScenesLasting(ctx context.Context, durations []float64, within float64) ([]server.Scene, error) {
	if len(durations) == 0 {
		return nil, nil
	}
	listed, err := s.c.FindAllVideos(ctx, covego.VideoFilter{}, nil)
	if err != nil {
		return nil, err
	}
	var ids []int
	for _, v := range listed {
		if slices.ContainsFunc(v.Files, func(f covego.VideoFile) bool {
			return slices.ContainsFunc(durations, func(d float64) bool { return math.Abs(d-f.Duration) <= within })
		}) {
			ids = append(ids, v.ID)
		}
	}
	return s.details(ctx, ids)
}

// AllScenes fetches every video in full, one request each.
func (s *Server) AllScenes(ctx context.Context) ([]server.Scene, error) {
	return s.scenes(ctx, covego.VideoFilter{})
}

func (s *Server) Generate(ctx context.Context, sceneIDs []string) error {
	if len(sceneIDs) == 0 {
		return nil
	}
	ids, err := atois(sceneIDs)
	if err != nil {
		return err
	}
	id, err := s.c.StartGenerate(ctx, covego.GenerateOptions{
		VideoIDs: ids, Thumbnails: true, Previews: true, Sprites: true, Phashes: true,
	})
	if err != nil {
		return err
	}
	_, err = s.wait(ctx, id, time.Second)
	return err
}

// PreviewFiles is none: Cove's generated files are not checked yet
// (CapPreviews).
func (s *Server) PreviewFiles(context.Context, server.File) ([]string, error) { return nil, nil }

func (s *Server) Studios(ctx context.Context) ([]server.StudioNode, error) {
	all, err := s.c.FindAllStudios(ctx, covego.StudioFilter{})
	if err != nil {
		return nil, err
	}
	out := make([]server.StudioNode, 0, len(all))
	for _, st := range all {
		n := server.StudioNode{
			ID: strconv.Itoa(st.ID), Name: st.Name,
			Used: st.VideoCount+st.ImageCount+st.GalleryCount+st.GroupCount+st.AudioCount+st.TextCount > 0,
		}
		if st.ParentID != nil {
			n.ParentID = strconv.Itoa(*st.ParentID)
		}
		out = append(out, n)
	}
	return out, nil
}

func (s *Server) SetStudioParent(ctx context.Context, id, parentID string) error {
	sid, err := atoi(id)
	if err != nil {
		return err
	}
	if parentID == "" {
		_, err = s.c.ClearStudioFields(ctx, sid, covego.StudioFieldParent)
		return err
	}
	pid, err := atoi(parentID)
	if err != nil {
		return err
	}
	_, err = s.c.UpdateStudio(ctx, sid, covego.StudioUpdate{ParentID: &pid})
	return err
}

func (s *Server) DeleteStudio(ctx context.Context, id string) error {
	sid, err := atoi(id)
	if err != nil {
		return err
	}
	return s.c.DeleteStudio(ctx, sid)
}

const tagBatch = 500

func (s *Server) TagGalleries(ctx context.Context, dir, performer, studio string) (int, int, error) {
	var pids []int
	var sid *int
	if performer != "" {
		p, err := s.c.FindPerformerByName(ctx, performer)
		if err != nil && !errors.Is(err, covego.ErrNotFound) {
			return 0, 0, err
		}
		if err == nil {
			pids = []int{p.ID}
		}
	}
	if studio != "" {
		st, err := s.c.FindStudioByName(ctx, studio)
		if err != nil && !errors.Is(err, covego.ErrNotFound) {
			return 0, 0, err
		}
		if err == nil {
			sid = &st.ID
		}
	}
	if pids == nil && sid == nil {
		// The destination has no such performer or studio yet.
		return 0, 0, nil
	}
	prefix := strings.TrimSuffix(dir, "/") + "/"
	found, err := s.c.FindAllGalleries(ctx, covego.GalleryFilter{PathIncludes: prefix})
	if err != nil {
		return 0, 0, err
	}
	// PathIncludes matches anywhere in the path; keep what is under dir. A
	// list leaves the paths out.
	mine := make([]bool, len(found))
	if err := parallel(ctx, len(found), func(ctx context.Context, i int) error {
		g, err := s.c.GetGallery(ctx, found[i].ID)
		if err != nil {
			return err
		}
		mine[i] = slices.ContainsFunc(g.Files, func(f covego.GalleryFile) bool { return strings.HasPrefix(f.Path, prefix) }) ||
			(g.FolderPath != nil && strings.HasPrefix(*g.FolderPath+"/", prefix))
		return nil
	}); err != nil {
		return 0, 0, err
	}
	var gids []int
	for i, g := range found {
		if mine[i] {
			gids = append(gids, g.ID)
		}
	}
	if len(gids) == 0 {
		return 0, 0, nil
	}
	iids, err := s.c.FindImageIDs(ctx, covego.ImageFilter{GalleryIDs: gids})
	if err != nil {
		return 0, 0, err
	}
	gu, iu := covego.GalleryBulkUpdate{StudioID: sid}, covego.ImageBulkUpdate{StudioID: sid}
	if pids != nil {
		gu.PerformerIDs, gu.PerformerMode = pids, covego.BulkAdd
		iu.PerformerIDs, iu.PerformerMode = pids, covego.BulkAdd
	}
	for ids := range slices.Chunk(gids, tagBatch) {
		if _, err := s.c.BulkUpdateGalleries(ctx, ids, gu); err != nil {
			return 0, 0, fmt.Errorf("galleries: %w", err)
		}
	}
	for ids := range slices.Chunk(iids, tagBatch) {
		if _, err := s.c.BulkUpdateImages(ctx, ids, iu); err != nil {
			return 0, 0, fmt.Errorf("images: %w", err)
		}
	}
	return len(gids), len(iids), nil
}

func (s *Server) Libraries(ctx context.Context) ([]string, error) {
	cfg, err := s.c.Config(ctx)
	if err != nil {
		return nil, err
	}
	paths, _ := cfg["covePaths"].([]any)
	var out []string
	for _, p := range paths {
		if m, ok := p.(map[string]any); ok {
			if path, ok := m["path"].(string); ok && path != "" {
				out = append(out, path)
			}
		}
	}
	return out, nil
}
