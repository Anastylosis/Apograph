package files

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
)

// Move renames from to to by link then unlink, so an existing target is
// never replaced. A target whose name differs only in case from another
// entry is refused too: the library is also served over SMB, where those
// are the same file. A change of case alone goes through a temporary name.
func Move(ctx context.Context, fs FS, from, to string) error {
	if from == to {
		return nil
	}
	dir, base := path.Split(to)
	entries, err := fs.ReadDir(ctx, path.Clean(dir))
	if err != nil && !errors.Is(err, ErrNotExist) {
		return err
	}
	caseOnly := false
	for _, e := range entries {
		if !strings.EqualFold(e.Name, base) {
			continue
		}
		if path.Join(dir, e.Name) == from {
			caseOnly = true
			continue
		}
		return fmt.Errorf("%w: %s (as %s)", ErrExist, to, e.Name)
	}
	if err := fs.MkdirAll(ctx, path.Clean(dir)); err != nil {
		return err
	}
	if caseOnly {
		tmp := CaseTemp(to)
		if err := linkUnlink(ctx, fs, from, tmp); err != nil {
			return err
		}
		from = tmp
	}
	return linkUnlink(ctx, fs, from, to)
}

func linkUnlink(ctx context.Context, fs FS, from, to string) error {
	if err := fs.Link(ctx, from, to); err != nil {
		return err
	}
	if err := fs.Remove(ctx, from); err != nil {
		return fmt.Errorf("files: %s is linked at %s but not removed: %w", from, to, err)
	}
	return nil
}

// CaseTemp is where Move parks a file between the two halves of a change of
// case.
func CaseTemp(to string) string { return to + ".apograph-case" }
