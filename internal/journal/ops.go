package journal

import (
	"context"
	"errors"
	"path"

	"github.com/Anastylosis/Apograph/internal/files"
)

// Move is files.Move, journaled.
func (j *Journal) Move(ctx context.Context, side string, fs files.FS, from, to string) error {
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
	created, err := missingDirs(ctx, fs, path.Dir(to))
	if err != nil {
		return err
	}
	return j.Do(Entry{Op: OpLink, Side: side, From: from, To: to, Created: created}, func() error {
		if err := fs.MkdirAll(ctx, path.Dir(to)); err != nil {
			return err
		}
		return fs.Link(ctx, from, to)
	})
}

// Write creates a file, journaled.
func (j *Journal) Write(ctx context.Context, side string, fs files.FS, to string, data []byte) error {
	created, err := missingDirs(ctx, fs, path.Dir(to))
	if err != nil {
		return err
	}
	return j.Do(Entry{Op: OpWrite, Side: side, To: to, Created: created}, func() error {
		if err := fs.MkdirAll(ctx, path.Dir(to)); err != nil {
			return err
		}
		return fs.WriteFile(ctx, to, data)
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
