// Package local is files.FS on this machine's own filesystem.
package local

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/Anastylosis/Apograph/internal/files"
)

type FS struct{}

var _ files.FS = FS{}

func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return errors.Join(files.ErrNotExist, err)
	case errors.Is(err, fs.ErrExist):
		return errors.Join(files.ErrExist, err)
	}
	return err
}

func info(fi fs.FileInfo) files.Info {
	return files.Info{Name: fi.Name(), Size: fi.Size(), IsDir: fi.IsDir(), ModTime: fi.ModTime(), Link: fi.Mode()&os.ModeSymlink != 0}
}

func (FS) Stat(_ context.Context, p string) (files.Info, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return files.Info{}, mapErr(err)
	}
	return info(fi), nil
}

func (FS) ReadDir(_ context.Context, dir string) ([]files.Info, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]files.Info, 0, len(des))
	for _, de := range des {
		fi, err := de.Info()
		if err != nil {
			return nil, mapErr(err)
		}
		out = append(out, info(fi))
	}
	return out, nil
}

func (FS) MkdirAll(_ context.Context, dir string) error { return mapErr(os.MkdirAll(dir, 0o755)) }

func (FS) Link(_ context.Context, oldPath, newPath string) error {
	return mapErr(os.Link(oldPath, newPath))
}

func (FS) Remove(_ context.Context, p string) error { return mapErr(os.Remove(p)) }

func (FS) ReadAt(_ context.Context, p string, off int64, n int) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, mapErr(err)
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, n)
	got, err := f.ReadAt(buf, off)
	if err != nil && (!errors.Is(err, io.EOF) || got != n) {
		return nil, err
	}
	return buf, nil
}

func (FS) ReadFile(_ context.Context, p string) ([]byte, error) {
	b, err := os.ReadFile(p)
	return b, mapErr(err)
}

func (FS) WriteFile(_ context.Context, p string, data []byte) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return mapErr(err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (FS) FreeSpace(_ context.Context, p string) (int64, error) { return freeSpace(p) }

func (FS) FilesystemID(_ context.Context, p string) (uint64, error) { return filesystemID(p) }

func (FS) Close() error { return nil }
