package storage

import (
	"context"
	"errors"
	"slices"
	"testing"
)

const zpoolStatus = `  pool: boot
 state: ONLINE
  scan: scrub repaired 0B in 00:01:02 with 0 errors on Sun Dec 13 03:46:04 2026
config:

	NAME        STATE     READ WRITE CKSUM
	boot        ONLINE       0     0     0

  pool: tank
 state: ONLINE
  scan: scrub in progress since Mon Dec 21 00:00:02 2026
	41.2T scanned at 1.10G/s, 39.8T issued at 1.02G/s, 88.0T total
	0B repaired, 45.23% done, 13:27:41 to go
config:

	NAME        STATE     READ WRITE CKSUM
	tank        ONLINE       0     0     0

  pool: spare
 state: DEGRADED
  scan: resilver in progress since Mon Dec 21 09:00:00 2026
	1.00T scanned at 1G/s, 0B issued at 0B/s, 9T total
	0B resilvered, 0.00% done, no estimated completion time
config:

  pool: old
 state: ONLINE
  scan: scrub paused since Mon Dec 21 09:00:00 2026
	0B repaired, 12.00% done
config:
errors: No known data errors
`

const mdstatText = `Personalities : [raid1] [raid6] [raid5] [raid4]
md1 : active raid1 sdb1[1] sda1[0]
      976630464 blocks super 1.2 [2/2] [UU]
        resync=DELAYED

md0 : active raid5 sde1[4] sdd1[2] sdc1[1]
      7813770240 blocks super 1.2 level 5, 512k chunk, algorithm 2 [3/3] [UUU]
      [==>..................]  check = 12.6% (492345678/3906885120) finish=287.5min speed=198000K/sec
      bitmap: 0/30 pages [0KB], 65536KB chunk

unused devices: <none>
`

type host map[string]string

func (h host) Run(_ context.Context, argv ...string) ([]byte, error) {
	out, ok := h[argv[0]]
	if !ok {
		return nil, errors.New("not found")
	}
	return []byte(out), nil
}

func TestBusy(t *testing.T) {
	for name, tc := range map[string]struct {
		host host
		want []string
	}{
		"nothing there": {host{}, nil},
		"idle":          {host{"cat": "Personalities : \nunused devices: <none>\n", "zpool": "no pools available\n"}, nil},
		"both": {host{"/usr/sbin/zpool": zpoolStatus, "cat": mdstatText}, []string{
			"tank: scrub in progress, 45.23% done, 13:27:41 to go",
			"spare: resilver in progress, 0.00% done",
			"md0: check in progress, 12.6% done, 287.5min to go",
		}},
	} {
		if got := Busy(context.Background(), tc.host); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestRecordSize(t *testing.T) {
	for name, tc := range map[string]struct {
		host host
		set  string
		size int64
		ok   bool
	}{
		"no zfs":   {host{}, "", 0, false},
		"small":    {host{"zfs": "tank/share\t65536\n"}, "tank/share", 65536, true},
		"in sbin":  {host{"/usr/sbin/zfs": "tank\t1048576\n"}, "tank", 1048576, true},
		"a volume": {host{"zfs": "tank/vol\t-\n"}, "tank/vol", 0, false},
	} {
		if set, size, ok := RecordSize(context.Background(), tc.host, "/share"); set != tc.set || size != tc.size || ok != tc.ok {
			t.Errorf("%s: %q %d %v", name, set, size, ok)
		}
	}
}
