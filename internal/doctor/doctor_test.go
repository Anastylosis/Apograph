package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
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
	dir := t.TempDir()
	data := []byte(strings.Repeat("apograph", 20000))
	if err := os.WriteFile(filepath.Join(dir, "v.mp4"), data, 0o644); err != nil {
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
		Space:      []Folder{{"library", dir}, {"quarantine", ""}},
		SameFS:     [][2]Folder{{{"a", dir}, {"b", t.TempDir()}}, {{"a", dir}, {"c", ""}}},
	}
	r := Run(context.Background(), side)
	c := checks(r)
	if c["server"].Status != OK || c["paths"].Status != OK || c["space library"].Status != OK || c["space quarantine"].Status != Skip ||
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
	dir := t.TempDir()
	if c := Journal(dir); c.Status != OK {
		t.Fatalf("%+v", c)
	}
	if err := os.WriteFile(filepath.Join(dir, "run-1.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := Journal(dir); c.Status != Warn {
		t.Fatalf("%+v", c)
	}
}

func TestWritableAndOutside(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if c := writable(ctx, "s", local.FS{}, Folder{"staging", filepath.Join(dir, "not", "yet")}); c.Status != OK || c.Detail != dir {
		t.Fatalf("%+v", c)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left %v", entries)
	}
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() != 0 {
		if c := writable(ctx, "s", local.FS{}, Folder{"q", ro}); c.Status != Fail {
			t.Fatalf("read-only: %+v", c)
		}
	}
	if c := writable(ctx, "s", local.FS{}, Folder{"q", ""}); c.Status != Skip {
		t.Fatalf("%+v", c)
	}
	srv := fakeServer{Server: memserver.New()}
	srv.Libs = []string{"/data/Videos/"}
	m, _ := pathmap.New(map[string]string{"/data": "/share"})
	for dir, want := range map[string]Status{
		"/share/Videos/.q": Warn, "/share/Videos": Warn, "/share/.q": OK, "/share/Videos2/q": OK, "/elsewhere": OK, "": Skip,
	} {
		if c := outside(ctx, Side{Name: "s", Map: m}, srv, Folder{"quarantine", dir}); c.Status != want {
			t.Errorf("%s: %+v", dir, c)
		}
	}
}
