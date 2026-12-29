package server

import (
	"context"
	"slices"
	"strings"
)

// Ignore names the scenes and files of a library that other tools hold.
type Ignore struct {
	// Tags leave out every scene carrying one of them, whatever its case.
	Tags []string
	// Path says whether a file, by its server path, is left out.
	Path func(serverPath string) bool
}

func (ig Ignore) empty() bool { return len(ig.Tags) == 0 && ig.Path == nil }

// WithIgnore is s with what ig names left out of every lookup of scenes
// and files: a scene with an ignored tag, and a file under an ignored path.
// A scene left with no file is left out too.
func WithIgnore(s Server, ig Ignore) Server {
	if ig.empty() {
		return s
	}
	return &ignoring{Server: s, ig: ig}
}

type ignoring struct {
	Server
	ig Ignore
}

func (s *ignoring) tagged(sc Scene) bool {
	return slices.ContainsFunc(sc.Tags, func(t string) bool {
		return slices.ContainsFunc(s.ig.Tags, func(x string) bool { return strings.EqualFold(t, x) })
	})
}

func (s *ignoring) path(p string) bool { return s.ig.Path != nil && s.ig.Path(p) }

// keep is sc without its ignored files, and false when nothing is left.
func (s *ignoring) keep(sc Scene) (Scene, bool) {
	if s.tagged(sc) {
		return sc, false
	}
	if len(sc.Files) == 0 {
		return sc, true
	}
	files := slices.DeleteFunc(slices.Clone(sc.Files), func(f File) bool { return s.path(f.Path) })
	sc.Files = files
	return sc, len(files) > 0
}

func (s *ignoring) scenes(in []Scene, err error) ([]Scene, error) {
	if err != nil {
		return nil, err
	}
	out := make([]Scene, 0, len(in))
	for _, sc := range in {
		if sc, ok := s.keep(sc); ok {
			out = append(out, sc)
		}
	}
	return out, nil
}

func (s *ignoring) ScenesByPerformer(ctx context.Context, name string) ([]Scene, error) {
	return s.scenes(s.Server.ScenesByPerformer(ctx, name))
}

func (s *ignoring) ScenesByStudio(ctx context.Context, name string) ([]Scene, error) {
	return s.scenes(s.Server.ScenesByStudio(ctx, name))
}

func (s *ignoring) AllScenes(ctx context.Context) ([]Scene, error) {
	return s.scenes(s.Server.AllScenes(ctx))
}

func (s *ignoring) ScenesLasting(ctx context.Context, durations []float64, within float64) ([]Scene, error) {
	return s.scenes(s.Server.ScenesLasting(ctx, durations, within))
}

func (s *ignoring) ScenesByStashID(ctx context.Context, ids []string) (map[string][]Scene, error) {
	found, err := s.Server.ScenesByStashID(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := map[string][]Scene{}
	for id, scs := range found {
		if kept, _ := s.scenes(scs, nil); len(kept) > 0 {
			out[id] = kept
		}
	}
	return out, nil
}

func (s *ignoring) ScenesByOshash(ctx context.Context, hashes []string) (map[string]Scene, error) {
	found, err := s.Server.ScenesByOshash(ctx, hashes)
	if err != nil {
		return nil, err
	}
	out := map[string]Scene{}
	for h, sc := range found {
		sc, ok := s.keep(sc)
		if ok && (len(sc.Files) == 0 || slices.ContainsFunc(sc.Files, func(f File) bool { return f.Oshash == h })) {
			out[h] = sc
		}
	}
	return out, nil
}

// OshashPaths asks for the scenes of what it found only when tags are
// ignored: the paths alone do not say.
func (s *ignoring) OshashPaths(ctx context.Context, hashes []string) (map[string][]string, error) {
	found, err := s.Server.OshashPaths(ctx, hashes)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for h, paths := range found {
		kept := slices.DeleteFunc(slices.Clone(paths), s.path)
		if len(paths) == 0 || len(kept) > 0 {
			out[h] = kept
		}
	}
	if len(s.ig.Tags) == 0 || len(out) == 0 {
		return out, nil
	}
	held := make([]string, 0, len(out))
	for h := range out {
		held = append(held, h)
	}
	slices.Sort(held)
	scenes, err := s.Server.ScenesByOshash(ctx, held)
	if err != nil {
		return nil, err
	}
	for h, sc := range scenes {
		if !s.tagged(sc) {
			continue
		}
		// Another scene may hold the same file.
		kept := slices.DeleteFunc(out[h], func(p string) bool {
			return slices.ContainsFunc(sc.Files, func(f File) bool { return f.Path == p })
		})
		if len(kept) == 0 {
			delete(out, h)
		} else {
			out[h] = kept
		}
	}
	return out, nil
}

// Held is, of hashes, those s has only in what it ignores, each with the
// server paths of those files. It is empty when s ignores nothing.
func Held(ctx context.Context, s Server, hashes []string) (map[string][]string, error) {
	w, ok := s.(interface {
		Held(context.Context, []string) (map[string][]string, error)
	})
	if !ok || len(hashes) == 0 {
		return nil, nil
	}
	return w.Held(ctx, hashes)
}

func (s *ignoring) Held(ctx context.Context, hashes []string) (map[string][]string, error) {
	all, err := s.Server.OshashPaths(ctx, hashes)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	found := make([]string, 0, len(all))
	for h := range all {
		found = append(found, h)
	}
	slices.Sort(found)
	kept, err := s.OshashPaths(ctx, found)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, h := range found {
		if _, ok := kept[h]; !ok {
			out[h] = all[h]
		}
	}
	return out, nil
}
