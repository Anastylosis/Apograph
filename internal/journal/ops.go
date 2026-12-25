package journal

import (
	"context"
	"errors"
	"path"

	"github.com/Anastylosis/Apograph/internal/files"
)

// Move is files.Move, journaled.
func (j *Journal) Move(ctx context.Context, side string, fs files.FS, from, to string) error {
	// Journaled, it would read as a link not yet unlinked, and undo would
	// remove the file.
	if from == to {
		return nil
	}
	// A taken name is refused before anything is journaled: undo must never
	// take someone else's file for one this run made.
	if err := files.Taken(ctx, fs, to, from); err != nil {
		return err
	}
	created, err := missingDirs(ctx, fs, path.Dir(to))
	if err != nil {
		return err
	}
	return j.Do(Entry{Op: OpMove, Side: side, From: from, To: to, Created: created}, func() error {
		return files.Move(ctx, fs, from, to)
	})
}

// Link makes a hard link at to, journaled.
func (j *Journal) Link(ctx context.Context, side string, fs files.FS, from, to string) error {
	if err := files.Taken(ctx, fs, to, ""); err != nil {
		return err
	}
	created, err := missingDirs(ctx, fs, path.Dir(to))
	if err != nil {
		return err
	}
	return j.Do(Entry{Op: OpLink, Side: side, From: from, To: to, Created: created}, func() error {
		if err := fs.MkdirAll(ctx, path.Dir(to)); err != nil {
			return errors.Join(files.ErrNotDone, err)
		}
		if err := fs.Link(ctx, from, to); err != nil {
			return errors.Join(files.ErrNotDone, err)
		}
		return nil
	})
}

// Write creates a file, journaled.
func (j *Journal) Write(ctx context.Context, side string, fs files.FS, to string, data []byte) error {
	if err := files.Taken(ctx, fs, to, ""); err != nil {
		return err
	}
	created, err := missingDirs(ctx, fs, path.Dir(to))
	if err != nil {
		return err
	}
	return j.Do(Entry{Op: OpWrite, Side: side, To: to, Created: created}, func() error {
		if err := fs.MkdirAll(ctx, path.Dir(to)); err != nil {
			return errors.Join(files.ErrNotDone, err)
		}
		if err := fs.WriteFile(ctx, to, data); err != nil {
			if errors.Is(err, files.ErrExist) {
				return errors.Join(files.ErrNotDone, err)
			}
			return err
		}
		return nil
	})
}

// missingDirs is dir and its parents that do not exist yet, innermost first.
func missingDirs(ctx context.Context, fs files.FS, dir string) ([]string, error) {
	var out []string
	for d := path.Clean(dir); d != "/" && d != "."; d = path.Dir(d) {
		_, err := fs.Stat(ctx, d)
		if err == nil {
			break
		}
		if !errors.Is(err, files.ErrNotExist) {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}
