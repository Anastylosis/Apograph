//go:build !unix

package local

import "errors"

func freeSpace(string) (int64, error) {
	return 0, errors.New("local: free space is only reported on unix")
}

func filesystemID(string) (uint64, error) {
	return 0, errors.New("local: filesystem ids are only reported on unix")
}
