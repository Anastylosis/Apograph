// Package storage asks a host whether its disks are busy with a scrub, a
// resilver or a RAID resync: a run reads every byte it verifies, and both
// crawl when they share the disks.
package storage

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/Anastylosis/Apograph/internal/files"
)

// Busy lists the maintenance under way on the host, one line each, as
// "tank: scrub in progress, 45.23% done, 05:12:33 to go". A host without
// ZFS or Linux RAID has none.
func Busy(ctx context.Context, r files.Runner) []string {
	var out []string
	// zpool lives in sbin, which a non-login shell may not search.
	for _, cmd := range []string{"zpool", "/usr/sbin/zpool", "/sbin/zpool"} {
		if b, err := r.Run(ctx, cmd, "status"); err == nil {
			out = append(out, zpool(string(b))...)
			break
		}
	}
	if b, err := r.Run(ctx, "cat", "/proc/mdstat"); err == nil {
		out = append(out, mdstat(string(b))...)
	}
	return out
}

// SmallRecords is the largest ZFS record size, in bytes, that counts as small for video.
const SmallRecords = 64 << 10

// RecordSize gives the ZFS dataset dir is on and its record size in bytes.
// ok is false where there is no telling: another filesystem, or no right to
// ask.
func RecordSize(ctx context.Context, r files.Runner, dir string) (dataset string, size int64, ok bool) {
	for _, cmd := range []string{"zfs", "/usr/sbin/zfs", "/sbin/zfs"} {
		b, err := r.Run(ctx, cmd, "list", "-H", "-p", "-o", "name,recordsize", dir)
		if err != nil {
			continue
		}
		name, value, _ := strings.Cut(strings.TrimSpace(string(b)), "\t")
		size, err = strconv.ParseInt(value, 10, 64)
		return name, size, err == nil && size > 0
	}
	return "", 0, false
}

var zpoolDone = regexp.MustCompile(`[\d.]+% done(?:, [^,\n]+ to go)?`)

func zpool(status string) []string {
	var out []string
	pool, doing := "", ""
	flush := func(progress string) {
		if doing == "" {
			return
		}
		line := pool + ": " + doing + " in progress"
		if progress != "" {
			line += ", " + progress
		}
		out = append(out, line)
		doing = ""
	}
	for _, l := range strings.Split(status, "\n") {
		t := strings.TrimSpace(l)
		if name, ok := strings.CutPrefix(t, "pool: "); ok {
			flush("")
			pool = name
			continue
		}
		if scan, ok := strings.CutPrefix(t, "scan: "); ok {
			if what, _, ok := strings.Cut(scan, " in progress"); ok {
				doing = what
			}
		}
		if p := zpoolDone.FindString(t); p != "" {
			flush(p)
		}
		if strings.HasPrefix(t, "config:") {
			flush("")
		}
	}
	flush("")
	return out
}

var mdProgress = regexp.MustCompile(`(resync|recovery|reshape|check|repair)\s*=\s*([\d.]+%)`)

func mdstat(status string) []string {
	var out []string
	array := ""
	for _, l := range strings.Split(status, "\n") {
		if name, _, ok := strings.Cut(l, " : "); ok && !strings.HasPrefix(l, " ") && name != "Personalities" {
			array = strings.TrimSpace(name)
			continue
		}
		m := mdProgress.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		line := array + ": " + m[1] + " in progress, " + m[2] + " done"
		if left := mdFinish.FindStringSubmatch(l); left != nil {
			line += ", " + left[1] + " to go"
		}
		out = append(out, line)
	}
	return out
}

var mdFinish = regexp.MustCompile(`finish=(\S+)`)
