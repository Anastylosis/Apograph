package files

import (
	"context"
	"encoding/binary"
	"fmt"
)

const oshashChunk = 64 * 1024

// Oshash is the OpenSubtitles hash Stash and Cove fingerprint files with:
// the size plus the little-endian uint64 sum of the first and last 64 KiB.
// It reads 128 KiB, so it is cheap over SSH.
func Oshash(ctx context.Context, fs FS, p string) (string, error) {
	info, err := fs.Stat(ctx, p)
	if err != nil {
		return "", err
	}
	size := info.Size
	if size < 8 {
		return "", fmt.Errorf("files: oshash of %s: only %d bytes", p, size)
	}
	n := int64(oshashChunk)
	if size < n {
		n = size
	}
	head, err := fs.ReadAt(ctx, p, 0, int(n))
	if err != nil {
		return "", err
	}
	tail, err := fs.ReadAt(ctx, p, size-n, int(n))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%016x", uint64(size)+sum64(head)+sum64(tail)), nil
}

func sum64(b []byte) uint64 {
	var s uint64
	for i := 0; i+8 <= len(b); i += 8 {
		s += binary.LittleEndian.Uint64(b[i:])
	}
	return s
}

// OshashBytes is Oshash of data held in memory.
func OshashBytes(data []byte) string {
	n := min(len(data), oshashChunk)
	return fmt.Sprintf("%016x", uint64(len(data))+sum64(data[:n])+sum64(data[len(data)-n:]))
}
