package text

import "testing"

func TestCount(t *testing.T) {
	for _, tc := range []struct {
		n    int
		noun string
		want string
	}{{1, "file", "1 file"}, {0, "file", "0 files"}, {2, "entry", "2 entries"}, {1, "gallery", "1 gallery"}, {3, "day", "3 days"}, {2, "batch", "2 batches"}, {2, "new file", "2 new files"}} {
		if got := Count(tc.n, tc.noun); got != tc.want {
			t.Errorf("%q, want %q", got, tc.want)
		}
	}
}
