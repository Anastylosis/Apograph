package files

import (
	"context"
	"errors"
	"path"
	"strings"
)

// Spelling maps the folders of a path to the spelling already on disk,
// whatever its case: over SMB two spellings are one folder, so a second
// one must never be made. Folder listings are cached; Forget drops them.
// A folder not on disk yet keeps the first spelling Resolve gave it, so
// two new paths never make two folders either.
type Spelling struct {
	fs      FS
	dirs    map[string][]Info
	planned map[string]string
}

func NewSpelling(fs FS) *Spelling {
	return &Spelling{fs: fs, dirs: map[string][]Info{}, planned: map[string]string{}}
}

// Resolve returns p with each folder below base spelled as on disk. base
// itself and the last element of p are kept as they are.
func (s *Spelling) Resolve(ctx context.Context, base, p string) (string, error) {
	base = path.Clean(base)
	rest, ok := strings.CutPrefix(p, base+"/")
	if !ok {
		return p, nil
	}
	parts := strings.Split(rest, "/")
	cur := base
	missing := false
	for _, part := range parts[:len(parts)-1] {
		next := ""
		if !missing {
			entries, err := s.list(ctx, cur)
			if err != nil {
				return "", err
			}
			for _, e := range entries {
				if e.IsDir && e.Name == part {
					next = part
					break
				}
				if e.IsDir && next == "" && strings.EqualFold(e.Name, part) {
					next = e.Name
				}
			}
		}
		if next != "" {
			cur = path.Join(cur, next)
			continue
		}
		// Nothing below a folder that does not exist yet.
		missing = true
		k := strings.ToLower(path.Join(cur, part))
		if sp, ok := s.planned[k]; ok {
			cur = sp
			continue
		}
		cur = path.Join(cur, part)
		s.planned[k] = cur
	}
	return path.Join(cur, parts[len(parts)-1]), nil
}

func (s *Spelling) list(ctx context.Context, dir string) ([]Info, error) {
	if e, ok := s.dirs[dir]; ok {
		return e, nil
	}
	e, err := s.fs.ReadDir(ctx, dir)
	if err != nil && !errors.Is(err, ErrNotExist) {
		return nil, err
	}
	s.dirs[dir] = e
	return e, nil
}

// Forget drops the cached listings of p's folders, after something was
// made in them.
func (s *Spelling) Forget(p string) {
	for d := path.Dir(p); ; d = path.Dir(d) {
		delete(s.dirs, d)
		if d == "/" || d == "." {
			return
		}
	}
}
