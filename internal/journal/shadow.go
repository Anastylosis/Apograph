package journal

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"

	"github.com/Anastylosis/Apograph/internal/files"
)

// shadow is a host's disk as a dry run would have changed it by now. One
// step of an undo often builds on the one before: a file placed and then
// renamed goes back by way of both names. What it has read it remembers.
type shadow struct {
	files.FS
	stats map[string]looked[files.Info]
	dirs  map[string]looked[[]files.Info]
	// made and gone are the names the dry run's steps gave and took.
	made map[string]files.Info
	gone map[string]bool
}

type looked[T any] struct {
	is  T
	err error
}

func newShadow(fs files.FS) *shadow {
	return &shadow{FS: fs, stats: map[string]looked[files.Info]{}, dirs: map[string]looked[[]files.Info]{},
		made: map[string]files.Info{}, gone: map[string]bool{}}
}

func remember[T any](seen map[string]looked[T], p string, look func() (T, error)) (T, error) {
	l, ok := seen[p]
	if !ok {
		l.is, l.err = look()
		if l.err == nil || errors.Is(l.err, files.ErrNotExist) {
			seen[p] = l
		}
	}
	return l.is, l.err
}

func (s *shadow) Stat(ctx context.Context, p string) (files.Info, error) {
	if info, ok := s.made[p]; ok {
		return info, nil
	}
	if s.gone[p] {
		return files.Info{}, fmt.Errorf("%w: %s", files.ErrNotExist, p)
	}
	return remember(s.stats, p, func() (files.Info, error) { return s.FS.Stat(ctx, p) })
}

func (s *shadow) ReadDir(ctx context.Context, dir string) ([]files.Info, error) {
	entries, err := remember(s.dirs, dir, func() ([]files.Info, error) { return s.FS.ReadDir(ctx, dir) })
	if err != nil && !errors.Is(err, files.ErrNotExist) {
		return nil, err
	}
	out := slices.DeleteFunc(slices.Clone(entries), func(e files.Info) bool { return s.gone[path.Join(dir, e.Name)] })
	for p, info := range s.made {
		if path.Dir(p) == dir {
			out, err = append(out, info), nil
		}
	}
	return out, err
}

func (s *shadow) Link(ctx context.Context, from, to string) error {
	info, err := s.Stat(ctx, from)
	if err != nil {
		return err
	}
	info.Name = path.Base(to)
	s.made[to] = info
	delete(s.gone, to)
	return nil
}

func (s *shadow) Remove(_ context.Context, p string) error {
	delete(s.made, p)
	s.gone[p] = true
	return nil
}

func (s *shadow) MkdirAll(context.Context, string) error { return nil }

func (s *shadow) WriteFile(context.Context, string, []byte) error {
	return errors.New("a dry run writes nothing")
}
