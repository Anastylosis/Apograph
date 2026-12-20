//go:build unix

package local

import "golang.org/x/sys/unix"

func freeSpace(p string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(p, &st); err != nil {
		return 0, mapErr(err)
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

func filesystemID(p string) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Stat(p, &st); err != nil {
		return 0, mapErr(err)
	}
	return uint64(st.Dev), nil
}
