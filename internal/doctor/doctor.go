// Package doctor checks that both sides are reachable and agree with the
// config: server and version, SSH, the path mapping and free space.
package doctor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/storage"
	"github.com/Anastylosis/Apograph/internal/text"
)

type Status string

const (
	OK   Status = "ok"
	Warn Status = "warn"
	Fail Status = "fail"
	Skip Status = "skip"
)

type Check struct {
	Side   string `json:"side"`
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
	// Err is what the server or the host failed with, where that is all
	// the check has to say.
	Err error `json:"-"`
}

// Side is one library as doctor sees it. Opening is left to doctor so a
// failure to connect is a check like any other.
type Side struct {
	Name       string
	OpenServer func(context.Context) (server.Server, error)
	// OpenFS is nil when no SSH host is configured.
	OpenFS func(context.Context) (files.FS, error)
	Map    *pathmap.Map
	// Space is the host folders whose free space matters, by label.
	Space []Folder
	// SameFS are pairs of folders files are hard-linked between, which must
	// be on one filesystem.
	SameFS [][2]Folder
	// Writable are folders Apograph writes in.
	Writable []Folder
	// Libraries are the folders videos are read from.
	Libraries []string
	// Checksum checks the host's sha256sum, which verify runs.
	Checksum bool
	// Extra are more checks on the open host.
	Extra func(ctx context.Context, fs files.FS) []Check
	// Outside are folders the server must not scan.
	Outside []Folder
	// ReadOnly has nothing written on the host, not even for a moment:
	// Writable is judged by the permissions.
	ReadOnly bool
}

type Folder struct {
	Label string
	Path  string
	// Skip says why the folder does not matter in this setup.
	Skip string
}

// Report is every check, in order.
type Report struct {
	Checks []Check `json:"checks"`
}

// Failed reports whether any check failed.
func (r Report) Failed() bool {
	for _, c := range r.Checks {
		if c.Status == Fail {
			return true
		}
	}
	return false
}

func Run(ctx context.Context, sides ...Side) Report {
	var r Report
	for _, s := range sides {
		r.Checks = append(r.Checks, side(ctx, s)...)
	}
	return r
}

func side(ctx context.Context, s Side) []Check {
	var out []Check
	add := func(name string, st Status, format string, args ...any) {
		out = append(out, Check{Side: s.Name, Name: name, Status: st, Detail: fmt.Sprintf(format, args...)})
	}

	failed := func(name string, err error) {
		out = append(out, Check{Side: s.Name, Name: name, Status: Fail, Detail: err.Error(), Err: err})
	}

	srv, err := s.OpenServer(ctx)
	if err != nil {
		failed("server", err)
	} else {
		info, err := srv.Info(ctx)
		switch {
		case err != nil:
			failed("server", err)
		case info.Problem != "":
			add("server", Fail, "%s %s: %s", srv.Kind(), info.Version, info.Problem)
		case !sameRelease(info.Version, info.Tested):
			add("server", Warn, "%s %s, tested against %s; %s", srv.Kind(), info.Version, info.Tested, text.Count(info.Scenes, "scene"))
		default:
			add("server", OK, "%s %s, %s", srv.Kind(), info.Version, text.Count(info.Scenes, "scene"))
		}
		if lacks := server.LacksList(srv); len(lacks) > 0 {
			add("capabilities", Warn, "steps needing these skip: %s", strings.Join(lacks, "; "))
		}
	}

	if s.OpenFS == nil {
		add("ssh", Skip, "no ssh host configured")
		return out
	}
	fs, err := s.OpenFS(ctx)
	if err != nil {
		failed("ssh", err)
		return out
	}
	defer func() { _ = fs.Close() }()
	add("ssh", OK, "%v", fs)
	if r, ok := fs.(files.Runner); ok {
		if v, err := r.Run(ctx, "rsync", "--version"); err != nil {
			add("rsync", Fail, "%v", err)
		} else {
			add("rsync", OK, "%s", firstLine(string(v)))
		}
	}

	out = append(out, latency(ctx, s.Name, fs))
	if r, ok := fs.(files.Runner); ok {
		if busy := storage.Busy(ctx, r); len(busy) > 0 {
			add("storage", Warn, "%s; copying and verifying will be slow until it is done", strings.Join(busy, "; "))
		} else {
			add("storage", OK, "no scrub, resilver or resync in progress")
		}
	}

	if srv != nil {
		out = append(out, mapping(ctx, s, srv, fs)...)
		for _, f := range s.Outside {
			out = append(out, outside(ctx, s, srv, f))
		}
	}
	for _, f := range s.Space {
		if f.Skip != "" || f.Path == "" {
			add("space "+f.Label, Skip, "%s", cmp.Or(f.Skip, "not configured"))
			continue
		}
		// A folder not made yet will be made on its nearest existing parent.
		dir, err := nearest(ctx, fs, f.Path)
		var n int64
		if err == nil {
			n, err = fs.FreeSpace(ctx, dir)
		}
		if err != nil {
			add("space "+f.Label, Fail, "%v", err)
			continue
		}
		note := ""
		if dir != f.Path {
			note = " (not made yet)"
		}
		add("space "+f.Label, OK, "%s%s: %s free", f.Path, note, Bytes(n))
	}
	if ids, ok := fs.(files.Filesystems); ok {
		for _, pair := range s.SameFS {
			out = append(out, sameFS(ctx, s.Name, ids, pair))
		}
	}
	for _, f := range s.Writable {
		if s.ReadOnly {
			out = append(out, permitted(ctx, s.Name, fs, f))
			continue
		}
		out = append(out, writable(ctx, s.Name, fs, f))
	}
	if r, ok := fs.(files.Runner); ok {
		out = append(out, records(ctx, s.Name, r, s.Libraries)...)
	}
	if r, ok := fs.(files.Runner); ok && s.Checksum {
		out = append(out, checksum(ctx, s.Name, r))
	}
	if s.Extra != nil {
		out = append(out, s.Extra(ctx, fs)...)
	}
	return out
}

// emptySHA256 is the sha256 of nothing.
const emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func checksum(ctx context.Context, side string, r files.Runner) Check {
	c := Check{Side: side, Name: "sha256sum"}
	out, err := r.Run(ctx, "sha256sum", "/dev/null")
	switch sum, _, _ := strings.Cut(string(out), " "); {
	case err != nil:
		c.Status, c.Detail = Fail, fmt.Sprintf("verify needs sha256sum: %v", err)
	case sum != emptySHA256:
		c.Status, c.Detail = Fail, fmt.Sprintf("sha256sum gave %q for an empty file", firstLine(string(out)))
	default:
		c.Status, c.Detail = OK, "works"
	}
	return c
}

// records warns about ZFS datasets cut into small records, one check for
// each: a big file then takes many more seeks to read.
func records(ctx context.Context, side string, r files.Runner, dirs []string) []Check {
	var out []Check
	seen := map[string]bool{}
	for _, dir := range dirs {
		name, size, ok := storage.RecordSize(ctx, r, dir)
		if !ok || seen[name] {
			continue
		}
		seen[name] = true
		c := Check{Side: side, Name: "zfs records", Status: OK, Detail: fmt.Sprintf("%s: %s", name, Bytes(size))}
		if size <= storage.SmallRecords {
			c.Status = Warn
			c.Detail = fmt.Sprintf("%s has a recordsize of %s, small for video: reading it takes many seeks. `zfs set recordsize=1M %s` suits big files better; it only affects files written from then on", name, Bytes(size), name)
		}
		out = append(out, c)
	}
	return out
}

// nearest is p or its nearest parent that exists: a folder not made yet
// will be made there.
func nearest(ctx context.Context, fs files.FS, p string) (string, error) {
	for {
		_, err := fs.Stat(ctx, p)
		if err == nil || !errors.Is(err, files.ErrNotExist) || p == "/" {
			return p, err
		}
		p = path.Dir(p)
	}
}

// writable creates and removes a file in f, or in the parent it will be
// made in.
func writable(ctx context.Context, side string, fs files.FS, f Folder) Check {
	c := Check{Side: side, Name: "write " + f.Label}
	if f.Path == "" {
		c.Status, c.Detail = Skip, "not configured"
		return c
	}
	dir, err := nearest(ctx, fs, f.Path)
	if err != nil {
		c.Status, c.Detail = Fail, fmt.Sprintf("%s: %v", f.Path, err)
		return c
	}
	probe := path.Join(dir, fmt.Sprintf(".apograph-doctor-%d", time.Now().UnixNano()))
	if err := fs.WriteFile(ctx, probe, nil); err != nil {
		c.Status, c.Detail = Fail, fmt.Sprintf("cannot write in %s: %v", dir, err)
		return c
	}
	if err := fs.Remove(ctx, probe); err != nil {
		c.Status, c.Detail = Fail, fmt.Sprintf("wrote %s but cannot remove it: %v", probe, err)
		return c
	}
	c.Status, c.Detail = OK, dir
	return c
}

// permitted is writable without writing: what the host says the folder's
// permissions allow.
func permitted(ctx context.Context, side string, fs files.FS, f Folder) Check {
	c := Check{Side: side, Name: "write " + f.Label}
	r, ok := fs.(files.Runner)
	if f.Path == "" || !ok {
		c.Status, c.Detail = Skip, "not configured"
		if !ok {
			c.Detail = "the host cannot run commands"
		}
		return c
	}
	dir, err := nearest(ctx, fs, f.Path)
	if err != nil {
		c.Status, c.Detail = Fail, fmt.Sprintf("%s: %v", f.Path, err)
		return c
	}
	out, err := r.Run(ctx, "sh", "-c", `if test -w "$1"; then echo yes; else echo no; fi`, "sh", dir)
	switch said := firstLine(string(out)); {
	case err != nil:
		c.Status, c.Detail = Skip, fmt.Sprintf("cannot tell for %s: %v", dir, err)
	case said == "yes":
		c.Status, c.Detail = OK, dir+" (by its permissions; nothing was written)"
	default:
		c.Status, c.Detail = Fail, "the permissions of "+dir+" do not let the SSH user write there"
	}
	return c
}

// farAway is the round trip above which a host counts as on another network.
const farAway = 15 * time.Millisecond

// latency measures a round trip to the host. The files do not pass through
// this machine, but every check does, and a lost connection cuts the run.
func latency(ctx context.Context, side string, fs files.FS) Check {
	c := Check{Side: side, Name: "latency"}
	var took []time.Duration
	for range 5 {
		start := time.Now()
		if _, err := fs.Stat(ctx, "/"); err != nil {
			c.Status, c.Detail = Warn, fmt.Sprintf("cannot measure it: %v", err)
			return c
		}
		took = append(took, time.Since(start))
	}
	// The best of a few: one slow answer says nothing about the distance.
	best := slices.Min(took)
	if best > farAway {
		c.Status = Warn
		c.Detail = fmt.Sprintf("%d ms away: a dropped connection cuts a run, so run Apograph on or next to one of the hosts", best.Milliseconds())
		return c
	}
	c.Status, c.Detail = OK, fmt.Sprintf("%.1f ms", float64(best.Microseconds())/1000)
	return c
}

// sourceAddress prints the address the host reaches $1 from.
const sourceAddress = `a=$(getent ahosts "$1" 2>/dev/null | awk 'NR==1{print $1}'); ip -o route get "${a:-$1}" 2>/dev/null | sed -n 's/.* src \([^ ]*\).*/\1/p'`

// loginHints match what ssh says to what to do about it; %s is the
// destination, and the first match wins.
var loginHints = []struct{ says, hint string }{
	{"bad owner or permissions", "the source user's ~/.ssh/config or key can be written or read by others: chmod 600 it there"},
	{"unprotected private key", "the key can be read by others: chmod 600 it on the source host"},
	{"identification has changed", "the destination's host key is not the one the source host knows: if that is expected, remove the old one there with ssh-keygen -R"},
	{"host key verification failed", "the source host does not know the destination's host key: log in once by hand from the source host to %s"},
	{"not accessible", "copy.key is a path on the source host, and it is not there"},
	{"permission denied", "the destination refused the key: add the source user's public key, or that of copy.key (a path on the source host), to authorized_keys there, and check that a from= limit on it allows the source's address"},
	{"could not resolve", "the source host cannot look the name up: set destination.ssh.direct to the address it can reach"},
	{"timed out", "the source host cannot reach it: check destination.ssh.direct and any firewall"},
	{"no route", "the source host cannot reach it: check destination.ssh.direct"},
	{"connection refused", "nothing answers on that port: check the port, and destination.ssh.direct"},
}

func loginHint(target, said string) string {
	said = strings.ToLower(said)
	for _, h := range loginHints {
		if strings.Contains(said, h.says) {
			return strings.ReplaceAll(h.hint, "%s", target)
		}
	}
	return ""
}

// Login checks that the source host can log in to host, the destination,
// the way rsync will: argv is the ssh command, run on the source host.
func Login(ctx context.Context, side string, fs files.FS, target, host string, argv []string) Check {
	c := Check{Side: side, Name: "copy login"}
	r, ok := fs.(files.Runner)
	if !ok {
		c.Status, c.Detail = Skip, "the host cannot run commands"
		return c
	}
	if _, err := r.Run(ctx, argv...); err != nil {
		said := strings.Join(strings.Fields(err.Error()), " ")
		from := ""
		if out, err := r.Run(ctx, "sh", "-c", sourceAddress, "sh", host); err == nil && len(strings.TrimSpace(string(out))) > 0 {
			from = " from " + firstLine(string(out))
		}
		c.Status, c.Detail = Fail, fmt.Sprintf("the source host cannot log in to %s%s without a password (rsync copies that way): %s", target, from, said)
		if hint := loginHint(target, said); hint != "" {
			c.Detail += "\nhint: " + hint
		}
		return c
	}
	c.Status, c.Detail = OK, "the source host logs in to "+target
	return c
}

// outside warns when a folder is inside one of the server's libraries: the
// server would scan what is put there back in.
func outside(ctx context.Context, s Side, srv server.Server, f Folder) Check {
	c := Check{Side: s.Name, Name: "outside " + f.Label}
	if f.Path == "" {
		c.Status, c.Detail = Skip, "not configured"
		return c
	}
	libs, err := srv.Libraries(ctx)
	if err != nil {
		c.Status, c.Detail, c.Err = Warn, fmt.Sprintf("cannot read the server's library folders: %v", err), err
		return c
	}
	sp := s.Map.ToServer(f.Path)
	for _, lib := range libs {
		lib = strings.TrimSuffix(lib, "/")
		if sp == lib || strings.HasPrefix(sp, lib+"/") {
			c.Status, c.Detail = Warn, fmt.Sprintf("%s is inside the server's library %s: the server scans it; exclude it there or move it", f.Path, lib)
			return c
		}
	}
	c.Status, c.Detail = OK, f.Path+" is outside the server's libraries"
	return c
}

func sameFS(ctx context.Context, side string, ids files.Filesystems, pair [2]Folder) Check {
	c := Check{Side: side, Name: "same fs " + pair[0].Label + "+" + pair[1].Label}
	if pair[0].Path == "" || pair[1].Path == "" {
		c.Status, c.Detail = Skip, "not configured"
		return c
	}
	var got [2]uint64
	for i, f := range pair {
		// A folder not made yet will be made on its nearest existing parent.
		p := f.Path
		id, err := ids.FilesystemID(ctx, p)
		for err != nil && errors.Is(err, files.ErrNotExist) && p != "/" {
			p = path.Dir(p)
			id, err = ids.FilesystemID(ctx, p)
		}
		if err != nil {
			c.Status, c.Detail = Fail, fmt.Sprintf("%s: %v", f.Path, err)
			return c
		}
		got[i] = id
	}
	if got[0] != got[1] {
		c.Status, c.Detail = Fail, fmt.Sprintf("%s and %s are on different filesystems; files are hard-linked between them", pair[0].Path, pair[1].Path)
		return c
	}
	c.Status, c.Detail = OK, pair[0].Path+" and "+pair[1].Path
	return c
}

// mapping stats one file the server knows through the host's view of it,
// and compares size and oshash.
func mapping(ctx context.Context, s Side, srv server.Server, fs files.FS) []Check {
	c := Check{Side: s.Name, Name: "paths"}
	f, ok, err := srv.AnyFile(ctx)
	switch {
	case err != nil:
		c.Status, c.Detail, c.Err = Fail, err.Error(), err
	case !ok:
		c.Status, c.Detail = Skip, "the server has no files to check the mapping with"
	default:
		_, host, covered := s.Map.Resolve(f.Path)
		if !covered {
			c.Status, c.Detail = Fail, fmt.Sprintf("no entry of %s.paths covers %s; map each library folder, to itself where server and host see the same path", s.Name, f.Path)
			break
		}
		info, err := fs.Stat(ctx, host)
		switch {
		case err != nil:
			c.Status, c.Detail = Fail, fmt.Sprintf("server file %s is %s on the host: %v", f.Path, host, err)
		case info.Size != f.Size:
			c.Status, c.Detail = Fail, fmt.Sprintf("%s: %d bytes on the host, %d on the server", host, info.Size, f.Size)
		case f.Oshash == "":
			c.Status, c.Detail = OK, fmt.Sprintf("%s -> %s (size matches; no oshash on the server)", f.Path, host)
		default:
			h, err := files.Oshash(ctx, fs, host)
			switch {
			case err != nil:
				c.Status, c.Detail = Fail, fmt.Sprintf("%s: %v", host, err)
			case h != f.Oshash:
				c.Status, c.Detail = Fail, fmt.Sprintf("%s: oshash %s on the host, %s on the server", host, h, f.Oshash)
			default:
				c.Status, c.Detail = OK, fmt.Sprintf("%s -> %s, oshash matches", f.Path, host)
			}
		}
	}
	return []Check{c}
}

// Journal warns about a run that did not finish: no new run starts until
// it is undone.
func Journal(dir string) Check {
	c := Check{Side: "local", Name: "journal"}
	left, err := journal.Unfinished(dir)
	switch {
	case err != nil:
		c.Status, c.Detail = Fail, err.Error()
	case len(left) > 0:
		c.Status, c.Detail = Warn, fmt.Sprintf("%s did not finish; `apograph undo` reverses it", left[0])
	default:
		c.Status, c.Detail = OK, "no unfinished run in "+dir
	}
	return c
}

// sameRelease compares major.minor: a patch release is not worth a warning.
func sameRelease(have, tested string) bool {
	mm := func(v string) string {
		parts := strings.SplitN(strings.TrimPrefix(v, "v"), ".", 3)
		if len(parts) < 2 {
			return v
		}
		return parts[0] + "." + parts[1]
	}
	return mm(have) == mm(tested)
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return strings.TrimSpace(s)
}

// Bytes formats n in binary units.
func Bytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
