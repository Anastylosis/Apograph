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
//
// An error that left both names as they were wraps ErrNotDone; one that
// left the file under both names wraps ErrHalfDone.
func Move(ctx context.Context, fs FS, from, to string) error {
	if from == to {
		return nil
	}
	notDone := func(err error) error { return errors.Join(ErrNotDone, err) }
	caseOnly, err := taken(ctx, fs, to, from)
	if err != nil {
		return notDone(err)
	}
	if err := fs.MkdirAll(ctx, path.Dir(to)); err != nil {
		return notDone(err)
	}
	if caseOnly {
		tmp := CaseTemp(to)
		if err := fs.Link(ctx, from, tmp); err != nil {
			return notDone(err)
		}
		if err := fs.Remove(ctx, from); err != nil {
			return fmt.Errorf("files: %s is linked at %s but not removed: %w", from, tmp, errors.Join(ErrHalfDone, err))
		}
		from = tmp
	} else if err := fs.Link(ctx, from, to); err != nil {
		return notDone(err)
	} else {
		return unlink(ctx, fs, from, to)
	}
	if err := fs.Link(ctx, from, to); err != nil {
		return err
	}
	return unlink(ctx, fs, from, to)
}

func mkdirFor(ctx context.Context, fs FS, to string) error {
	if err := fs.MkdirAll(ctx, path.Dir(to)); err != nil {
		return errors.Join(ErrNotDone, err)
	}
	return nil
}

func unlink(ctx context.Context, fs FS, from, to string) error {
	if err := fs.Remove(ctx, from); err != nil {
		return fmt.Errorf("files: %s is linked at %s but not removed: %w", from, to, errors.Join(ErrHalfDone, err))
	}
	return nil
}

// Taken fails with ErrExist when to's name is used in its folder, whatever
// the case, other than by except.
func Taken(ctx context.Context, fs FS, to, except string) error {
	_, err := taken(ctx, fs, to, except)
	return err
}

// taken is Taken; it also reports whether except is to with another case.
func taken(ctx context.Context, fs FS, to, except string) (bool, error) {
	entries, err := fs.ReadDir(ctx, path.Dir(to))
	if err != nil && !errors.Is(err, ErrNotExist) {
		return false, err
	}
	return takenIn(entries, to, except)
}

// takenIn is taken, given the entries of to's folder.
func takenIn(entries []Info, to, except string) (bool, error) {
	dir, base := path.Split(to)
	caseOnly := false
	for _, e := range entries {
		if !strings.EqualFold(e.Name, base) {
			continue
		}
		if path.Join(dir, e.Name) == except {
			caseOnly = true
			continue
		}
		return false, fmt.Errorf("%w: %s (as %s)", ErrExist, to, e.Name)
	}
	return caseOnly, nil
}

// CaseTemp is where Move parks a file between the two halves of a change of
// case.
func CaseTemp(to string) string { return to + ".apograph-case" }
