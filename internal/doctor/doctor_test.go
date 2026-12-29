package doctor

import (
	"context"
	"errors"
	"os"
	"path"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/local"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/memserver"
)

type fakeServer struct {
	*memserver.Server
	info server.Info
	file server.File
}

func (f fakeServer) Kind() string                              { return "stash" }
func (f fakeServer) Info(context.Context) (server.Info, error) { return f.info, nil }
func (f fakeServer) Lacks() map[server.Capability]string       { return nil }
func (f fakeServer) AnyFile(context.Context) (server.File, bool, error) {
	return f.file, f.file.Path != "", nil
}

func checks(r Report) map[string]Check {
	m := map[string]Check{}
	for _, c := range r.Checks {
		m[c.Name] = c
	}
	return m
}

func TestMappingAndVersion(t *testing.T) {
	dir := fstest.TempDir(t)
	data := []byte(strings.Repeat("apograph", 20000))
	if err := os.WriteFile(path.Join(dir, "v.mp4"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	m, _ := pathmap.New(map[string]string{"/data": dir})
	srv := fakeServer{
		Server: memserver.New(),
		info:   server.Info{Version: "v0.32.3", Tested: "v0.32.1", Scenes: 1},
		file:   server.File{Path: "/data/v.mp4", Size: int64(len(data)), Oshash: files.OshashBytes(data)},
	}
	side := Side{
		Name:       "source",
		OpenServer: func(context.Context) (server.Server, error) { return srv, nil },
		OpenFS:     func(context.Context) (files.FS, error) { return local.FS{}, nil },
		Map:        m,
		Space:      []Folder{{Label: "library", Path: dir}, {Label: "quarantine"}, {Label: "later", Path: path.Join(dir, "not", "yet")}, {Label: "unused", Path: dir, Skip: "copy mode"}},
		SameFS:     [][2]Folder{{{Label: "a", Path: dir}, {Label: "b", Path: fstest.TempDir(t)}}, {{Label: "a", Path: dir}, {Label: "c", Path: ""}}},
	}
	r := Run(context.Background(), side)
	c := checks(r)
	if c["server"].Status != OK || c["paths"].Status != OK || c["space library"].Status != OK || c["space quarantine"].Status != Skip ||
		c["space later"].Status != OK || !strings.Contains(c["space later"].Detail, "not made yet") || c["space unused"].Detail != "copy mode" ||
		c["latency"].Status != OK ||
		c["same fs a+b"].Status != OK || c["same fs a+c"].Status != Skip {
		t.Fatalf("%+v", r)
	}
	if r.Failed() {
		t.Fatal("failed")
	}

	srv.info.Version = "v0.33.0"
	srv.file.Oshash = "0000000000000000"
	c = checks(Run(context.Background(), Side{Name: "s", Map: m,
		OpenServer: func(context.Context) (server.Server, error) { return srv, nil },
		OpenFS:     func(context.Context) (files.FS, error) { return local.FS{}, nil },
	}))
	if c["server"].Status != Warn || c["paths"].Status != Fail {
		t.Fatalf("%+v", c)
	}
}

func TestUncoveredPath(t *testing.T) {
	m, _ := pathmap.New(nil)
	srv := fakeServer{Server: memserver.New(), file: server.File{Path: "/data/v.mp4", Size: 1}}
	c := checks(Run(context.Background(), Side{Name: "source", Map: m,
		OpenServer: func(context.Context) (server.Server, error) { return srv, nil },
		OpenFS:     func(context.Context) (files.FS, error) { return local.FS{}, nil },
	}))["paths"]
	if c.Status != Fail || !strings.Contains(c.Detail, "source.paths") {
		t.Fatalf("%+v", c)
	}
}

func TestUnreachable(t *testing.T) {
	r := Run(context.Background(), Side{
		Name:       "destination",
		OpenServer: func(context.Context) (server.Server, error) { return nil, errors.New("refused") },
	})
	c := checks(r)
	if c["server"].Status != Fail || c["ssh"].Status != Skip || !r.Failed() {
		t.Fatalf("%+v", r)
	}
}

func TestBytes(t *testing.T) {
	for n, want := range map[int64]string{512: "512 B", 2048: "2.0 KiB", 3 << 40: "3.0 TiB"} {
		if got := Bytes(n); got != want {
			t.Errorf("Bytes(%d) = %s", n, got)
		}
	}
}

func TestJournalCheck(t *testing.T) {
	dir := fstest.TempDir(t)
	if c := Journal(dir); c.Status != OK {
		t.Fatalf("%+v", c)
	}
	if err := os.WriteFile(path.Join(dir, "run-1.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := Journal(dir); c.Status != Warn {
		t.Fatalf("%+v", c)
	}
}

func TestWritableAndOutside(t *testing.T) {
	ctx := context.Background()
	dir := fstest.TempDir(t)
	if c := writable(ctx, "s", local.FS{}, Folder{Label: "staging", Path: path.Join(dir, "not", "yet")}); c.Status != OK || c.Detail != dir {
		t.Fatalf("%+v", c)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left %v", entries)
	}
	ro := path.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() > 0 { // neither root nor Windows, which ignore the mode
		if c := writable(ctx, "s", local.FS{}, Folder{Label: "q", Path: ro}); c.Status != Fail {
			t.Fatalf("read-only: %+v", c)
		}
	}
	if c := writable(ctx, "s", local.FS{}, Folder{Label: "q", Path: ""}); c.Status != Skip {
		t.Fatalf("%+v", c)
	}
	srv := fakeServer{Server: memserver.New()}
	srv.Libs = []string{"/data/Videos/"}
	m, _ := pathmap.New(map[string]string{"/data": "/share"})
	for dir, want := range map[string]Status{
		"/share/Videos/.q": Warn, "/share/Videos": Warn, "/share/.q": OK, "/share/Videos2/q": OK, "/elsewhere": OK, "": Skip,
	} {
		if c := outside(ctx, Side{Name: "s", Map: m}, srv, Folder{Label: "quarantine", Path: dir}); c.Status != want {
			t.Errorf("%s: %+v", dir, c)
		}
	}
}

// sshHost runs no commands but answers them as an SSH host would.
type sshHost struct {
	local.FS
	fails string
}

func (h sshHost) Run(_ context.Context, argv ...string) ([]byte, error) {
	if argv[0] == "ssh" && h.fails != "" {
		return nil, errors.New("source: ssh: Process exited with status 255: " + h.fails)
	}
	if argv[0] == "sh" {
		return []byte("192.0.2.7\n"), nil
	}
	return nil, nil
}

func TestLoginHints(t *testing.T) {
	argv := []string{"ssh", "nas@dest.example.test", "true"}
	login := func(fails string) Check {
		return Login(context.Background(), "source", sshHost{fails: fails}, "nas@dest.example.test:22", "dest.example.test", argv)
	}
	if c := login(""); c.Status != OK {
		t.Fatalf("%+v", c)
	}
	for said, hint := range map[string]string{
		"Bad owner or permissions on /home/nas/.ssh/config":                                   "chmod 600",
		"No ED25519 host key is known for x\r\nHost key verification failed.":                 "log in once by hand from the source host to nas@dest.example.test:22",
		"@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @\nHost key verification failed.": "ssh-keygen -R",
		"nas@dest.example.test: Permission denied (publickey).":                               "copy.key",
		"ssh: connect to host dest.example.test port 22: Connection timed out":                "destination.ssh.direct",
	} {
		c := login(said)
		if c.Status != Fail || !strings.Contains(c.Detail, "hint: ") || !strings.Contains(c.Detail, hint) || !strings.Contains(c.Detail, "from 192.0.2.7") {
			t.Errorf("%q: %+v", said, c)
		}
	}
	if c := login("something new"); c.Status != Fail || strings.Contains(c.Detail, "hint") {
		t.Errorf("%+v", c)
	}
}

// zfsHost has a dataset for each folder.
type zfsHost map[string]string

func (h zfsHost) Run(_ context.Context, argv ...string) ([]byte, error) {
	if out, ok := h[argv[len(argv)-1]]; ok && argv[0] == "zfs" {
		return []byte(out), nil
	}
	return nil, errors.New("not found")
}

func TestRecords(t *testing.T) {
	h := zfsHost{"/share/a": "tank/share\t65536\n", "/share/b": "tank/share\t65536\n", "/fast": "tank/video\t1048576\n"}
	got := records(context.Background(), "source", h, []string{"/share/a", "/share/b", "/fast", "/elsewhere"})
	if len(got) != 2 || got[0].Status != Warn || !strings.Contains(got[0].Detail, "64.0 KiB") || !strings.Contains(got[0].Detail, "recordsize=1M tank/share") || got[1].Status != OK {
		t.Fatalf("%+v", got)
	}
}

// asking answers `test -w` with what, and refuses to be written to.
type asking struct {
	local.FS
	t    *testing.T
	what string
	err  error
}

func (a asking) Run(context.Context, ...string) ([]byte, error) { return []byte(a.what), a.err }

func (a asking) WriteFile(context.Context, string, []byte) error {
	a.t.Error("it wrote a file")
	return nil
}

func TestReadOnlyWritesNothing(t *testing.T) {
	dir := fstest.TempDir(t)
	for _, c := range []struct {
		fs   asking
		want Status
	}{
		{asking{what: "yes\n"}, OK}, {asking{what: "no\n"}, Fail}, {asking{err: errors.New("no shell")}, Skip},
	} {
		c.fs.t = t
		rep := Run(context.Background(), Side{
			Name: "s", ReadOnly: true, Writable: []Folder{{Label: "staging", Path: path.Join(dir, "not", "yet")}},
			OpenServer: func(context.Context) (server.Server, error) { return nil, errors.New("offline") },
			OpenFS:     func(context.Context) (files.FS, error) { return c.fs, nil },
		})
		got := checks(rep)
		if got["write staging"].Status != c.want || got["server"].Err == nil {
			t.Errorf("%+v", got)
		}
	}
	if c := permitted(context.Background(), "s", asking{t: t}, Folder{Label: "q"}); c.Status != Skip {
		t.Errorf("%+v", c)
	}
}
