// Package files is how Apograph touches a library's files on its host: a
// small FS interface (local for tests, SSH for the NASes) and the safe
// operations built on it. Paths are host paths, POSIX style.
package files

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	ErrNotExist = errors.New("files: does not exist")
	// ErrExist means the target is taken, possibly by a name that differs
	// only in case. Nothing is ever overwritten.
	ErrExist = errors.New("files: target exists")
	// ErrNotDone marks a failure that left everything as it was.
	ErrNotDone = errors.New("files: nothing was done")
	// ErrHalfDone marks a move left between its link and its unlink: both
	// names are the file.
	ErrHalfDone = errors.New("files: move half done")
)

// Info describes one path.
type Info struct {
	Name    string
	Size    int64
	IsDir   bool
	ModTime time.Time
	// Link means a folder's listing shows a symbolic link: the rest is about
	// the link, not the file it leads to.
	Link bool
}

// FS is the primitives a backend provides. Every write refuses to replace
// an existing path.
type FS interface {
	Stat(ctx context.Context, path string) (Info, error)
	// ReadDir of a missing directory is ErrNotExist.
	ReadDir(ctx context.Context, dir string) ([]Info, error)
	MkdirAll(ctx context.Context, dir string) error
	// Link makes a hard link; ErrExist if newPath exists.
	Link(ctx context.Context, oldPath, newPath string) error
	// Remove deletes a file or an empty directory.
	Remove(ctx context.Context, path string) error
	ReadAt(ctx context.Context, path string, off int64, n int) ([]byte, error)
	ReadFile(ctx context.Context, path string) ([]byte, error)
	// WriteFile creates path; ErrExist if it exists.
	WriteFile(ctx context.Context, path string, data []byte) error
	// FreeSpace is the bytes available to this user on path's filesystem.
	FreeSpace(ctx context.Context, path string) (int64, error)
	Close() error
}

// Runner is an FS whose host can run commands (SSH).
type Runner interface {
	Run(ctx context.Context, argv ...string) ([]byte, error)
}

// Streamer is an FS whose host runs commands, feeding stdin and passing
// stdout on line by line.
type Streamer interface {
	FS
	Runner
	Stream(ctx context.Context, stdin io.Reader, line func(string), argv ...string) error
}

// Filesystems is an FS that can tell which filesystem a path is on: two
// paths with the same id can be hard-linked to each other.
type Filesystems interface {
	FilesystemID(ctx context.Context, path string) (uint64, error)
}
