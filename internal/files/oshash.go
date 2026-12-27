package files

import (
	"context"
	"fmt"

	"github.com/Anastylosis/mediahash/oshash"
)

// Oshash is the OpenSubtitles hash Stash and Cove fingerprint files with. It
// reads 128 KiB, so it is cheap over SSH.
func Oshash(ctx context.Context, fs FS, p string) (string, error) {
	info, err := fs.Stat(ctx, p)
	if err != nil {
		return "", err
	}
	n, err := oshash.ChunkLen(info.Size)
	if err != nil {
		return "", fmt.Errorf("files: oshash of %s: %w", p, err)
	}
	head, err := fs.ReadAt(ctx, p, 0, n)
	if err != nil {
		return "", err
	}
	tail, err := fs.ReadAt(ctx, p, info.Size-int64(n), n)
	if err != nil {
		return "", err
	}
	h, err := oshash.Sum(info.Size, head, tail)
	if err != nil {
		return "", fmt.Errorf("files: oshash of %s: %w", p, err)
	}
	return h, nil
}

// OshashBytes is Oshash of data held in memory, or "" when it is too small to
// have one.
func OshashBytes(data []byte) string {
	h, err := oshash.FromBytes(data)
	if err != nil {
		return ""
	}
	return h
}
