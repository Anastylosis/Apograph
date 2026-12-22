// Package doctor checks that both sides are reachable and agree with the
// config: server and version, SSH, the path mapping and free space.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/server"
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
}

type Folder struct {
	Label string
	Path  string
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

	srv, err := s.OpenServer(ctx)
	if err != nil {
		add("server", Fail, "%v", err)
	} else {
		info, err := srv.Info(ctx)
		switch {
		case err != nil:
			add("server", Fail, "%v", err)
		case info.Problem != "":
			add("server", Fail, "%s %s: %s", srv.Kind(), info.Version, info.Problem)
		case !sameRelease(info.Version, info.Tested):
			add("server", Warn, "%s %s, tested against %s; %d scenes", srv.Kind(), info.Version, info.Tested, info.Scenes)
		default:
			add("server", OK, "%s %s, %d scenes", srv.Kind(), info.Version, info.Scenes)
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
		add("ssh", Fail, "%v", err)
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

	if srv != nil {
		out = append(out, mapping(ctx, s, srv, fs)...)
	}
	for _, f := range s.Space {
		if f.Path == "" {
			add("space "+f.Label, Skip, "not configured")
			continue
		}
		n, err := fs.FreeSpace(ctx, f.Path)
		if err != nil {
			add("space "+f.Label, Fail, "%s: %v", f.Path, err)
			continue
		}
		add("space "+f.Label, OK, "%s: %s free", f.Path, Bytes(n))
	}
	if ids, ok := fs.(files.Filesystems); ok {
		for _, pair := range s.SameFS {
			out = append(out, sameFS(ctx, s.Name, ids, pair))
		}
	}
	return out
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
		c.Status, c.Detail = Fail, err.Error()
	case !ok:
		c.Status, c.Detail = Skip, "the server has no files to check the mapping with"
	default:
		host := s.Map.ToHost(f.Path)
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
