package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/local"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/memserver"
)

// host stands in for a NAS: local folders, and the few commands a run has
// it carry out. The paths in rsync's destination are this machine's too.
type host struct {
	local.FS
	// down makes every call fail as on a lost connection.
	down bool
	// full leaves this many bytes free, when set.
	full int64
	// before runs ahead of each call that reads or changes files.
	before func() error
	// badSums has sha256sum give a wrong sum.
	badSums bool
}

func (h *host) FreeSpace(ctx context.Context, p string) (int64, error) {
	if h.full > 0 {
		return h.full, nil
	}
	return h.FS.FreeSpace(ctx, p)
}

func (h *host) String() string { return "nas@fake" }

func (h *host) lost() error {
	if h.down {
		return ssh.ErrDown
	}
	if h.before != nil {
		return h.before()
	}
	return nil
}

func (h *host) Stat(ctx context.Context, p string) (files.Info, error) {
	if err := h.lost(); err != nil {
		return files.Info{}, err
	}
	return h.FS.Stat(ctx, p)
}

func (h *host) ReadDir(ctx context.Context, p string) ([]files.Info, error) {
	if err := h.lost(); err != nil {
		return nil, err
	}
	return h.FS.ReadDir(ctx, p)
}

func (h *host) MkdirAll(ctx context.Context, p string) error {
	if err := h.lost(); err != nil {
		return err
	}
	return h.FS.MkdirAll(ctx, p)
}

func (h *host) Link(ctx context.Context, from, to string) error {
	if err := h.lost(); err != nil {
		return err
	}
	return h.FS.Link(ctx, from, to)
}

func (h *host) Remove(ctx context.Context, p string) error {
	if err := h.lost(); err != nil {
		return err
	}
	return h.FS.Remove(ctx, p)
}

func (h *host) ReadFile(ctx context.Context, p string) ([]byte, error) {
	if err := h.lost(); err != nil {
		return nil, err
	}
	return h.FS.ReadFile(ctx, p)
}

func (h *host) WriteFile(ctx context.Context, p string, data []byte) error {
	if err := h.lost(); err != nil {
		return err
	}
	return h.FS.WriteFile(ctx, p, data)
}

func (h *host) Run(_ context.Context, argv ...string) ([]byte, error) {
	if err := h.lost(); err != nil {
		return nil, err
	}
	last := argv[len(argv)-1]
	switch {
	case argv[0] == "sh" && strings.Contains(argv[2], "test -w"):
		return []byte("yes\n"), nil
	case last == "/dev/null":
		return fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(nil), last), nil
	case slices.Contains(argv, "sha256sum"):
		data, err := os.ReadFile(last)
		if h.badSums {
			data = append(data, 0)
		}
		return fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(data), last), err
	case argv[0] == "rsync" || argv[0] == "ssh" || last == "true":
		return []byte("fine\n"), nil
	}
	return nil, fmt.Errorf("%s: not found", argv[0])
}

func (h *host) Stream(ctx context.Context, stdin io.Reader, line func(string), argv ...string) error {
	root := argv[len(argv)-2]
	_, to, _ := strings.Cut(argv[len(argv)-1], ":")
	list, err := io.ReadAll(stdin)
	if err != nil {
		return err
	}
	for rel := range strings.SplitSeq(strings.TrimSuffix(string(list), "\x00"), "\x00") {
		if err := errors.Join(ctx.Err(), h.lost()); err != nil {
			return err
		}
		data, err := os.ReadFile(path.Join(root, rel))
		if errors.Is(err, fs.ErrNotExist) && slices.Contains(argv, "--ignore-missing-args") {
			continue
		}
		if err == nil {
			err = os.MkdirAll(path.Dir(path.Join(to, rel)), 0o755)
		}
		if err == nil {
			err = os.WriteFile(path.Join(to, rel), data, 0o644)
		}
		if err != nil {
			return err
		}
		line(strings.TrimPrefix(rel, "./"))
	}
	return nil
}

// world is a source and a destination library, each with a server, and the
// config that joins them.
type world struct {
	t          *testing.T
	dir        string
	config     string
	src, dst   *memserver.Server
	srcH, dstH *host
	// solo is the source's studio, woman and man its performers.
	solo, woman, man string
}

const worldConfig = `
mode: move
source:
  server: {kind: stash, url: "http://source.test"}
  ssh: {host: source.test, user: nas}
  paths: {/media: DIR/catchall}
  generated: DIR/generated-source
destination:
  server: {kind: cove, url: "http://destination.test"}
  ssh: {host: destination.test, user: nas}
  paths: {/media: DIR/curated}
  staging: DIR/curated/incoming
  generated: DIR/generated-destination
layout:
  dest_root: DIR/curated/videos
  brands: [Net]
extras:
  flatten: true
  links: DIR/curated/performers
  photos: {from: [DIR/catchall/Videos], dir: DIR/curated/photos}
quarantine:
  dir: DIR/catchall/.quarantine
  destination_dir: DIR/curated/.quarantine
list: list.yaml
journal: journal
reports: reports
`

// newWorld is a source library of three files by performer Ada, two of
// them of studio Solo, and an empty destination.
func newWorld(t *testing.T) *world {
	t.Helper()
	return newWorldIn(t, fstest.TempDir(t))
}

func newWorldIn(t *testing.T, dir string) *world {
	t.Helper()
	w := &world{t: t, dir: dir, src: memserver.New(), dst: memserver.New(), srcH: &host{}, dstH: &host{}}
	w.src.Libs, w.dst.Libs = []string{"/media/Videos"}, []string{"/media/videos"}
	w.config = path.Join(w.dir, "config.yaml")
	w.write("config.yaml", strings.ReplaceAll(worldConfig, "DIR", w.dir))

	net := w.src.AddStudio("Net", "")
	w.solo = w.src.AddStudio("Solo", net)
	w.woman = w.src.AddPerformer("Ada", "FEMALE")
	w.man = w.src.AddPerformer("Bob", "MALE")
	tag := w.src.AddTag("outdoor")
	w.addSource("Solo/one.mp4", server.Scene{Title: "One", Date: "2021-05-06"}, w.solo, tag)
	w.write("catchall/Videos/Solo/one.en.srt", "a subtitle")
	w.addSource("Solo/two.mp4", server.Scene{Title: "Two", Date: "2022-01-02"}, w.solo)
	w.addSource("loose/three.mp4", server.Scene{Title: "Three"}, "")
	w.dst.OnScan = w.scan(path.Join(w.dir, "curated"))
	w.src.OnScan = w.scan(path.Join(w.dir, "catchall"))

	server0, fs0 := dialServer, dialFS
	t.Cleanup(func() { dialServer, dialFS = server0, fs0 })
	dialServer = func(_ context.Context, name string, _ config.Server, _ config.Prompter) (server.Server, error) {
		if name == "source" {
			return w.src, nil
		}
		return w.dst, nil
	}
	dialFS = func(_ context.Context, s config.SSH) (files.FS, error) {
		if s.Host == "source.test" {
			return w.srcH, w.srcH.lost()
		}
		return w.dstH, w.dstH.lost()
	}
	return w
}

func (w *world) write(rel, data string) {
	w.t.Helper()
	p := path.Join(w.dir, rel)
	if err := os.MkdirAll(path.Dir(p), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// clip is a file big enough for an oshash, different for each name.
func clip(name string) string { return strings.Repeat("clip "+name+"\n", 100<<10/(len(name)+6)) }

func (w *world) addSource(rel string, sc server.Scene, studio string, tags ...string) string {
	data := clip(rel)
	w.write("catchall/Videos/"+rel, data)
	phash := files.OshashBytes([]byte(data)) // as different as the clips
	if sc.Title == "One" {
		phash = "ff00ff00ff00ff00"
	}
	sc.Files = []server.File{{
		Path: "/media/Videos/" + rel, Size: int64(len(data)), Oshash: files.OshashBytes([]byte(data)),
		Phash: phash, Duration: 60, Height: 720, Codec: "h264",
	}}
	return w.src.AddScene(sc, studio, []string{w.woman, w.man}, tags)
}

// scan is what a server's scan does: it learns new files, notices moved
// ones by their oshash, and knows root as /media.
func (w *world) scan(root string) func(*memserver.Server, []string) error {
	return func(s *memserver.Server, paths []string) error {
		for _, p := range paths {
			at := root + strings.TrimPrefix(p, "/media")
			err := filepath.WalkDir(at, func(f string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() || path.Ext(f) != ".mp4" {
					return err
				}
				data, err := os.ReadFile(f)
				if err != nil {
					return err
				}
				w.learn(s, root, filepath.ToSlash(f), data)
				return nil
			})
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		return nil
	}
}

func (w *world) learn(s *memserver.Server, root, f string, data []byte) {
	known := "/media" + strings.TrimPrefix(f, root)
	if _, _, ok := s.FileByPath(known); ok {
		return
	}
	hash := files.OshashBytes(data)
	for _, sc := range s.Scenes() {
		for i, old := range sc.Files {
			if old.Oshash == hash && !fstest.Present(root+strings.TrimPrefix(old.Path, "/media")) {
				s.MoveFile(sc.ID, i, known)
				return
			}
		}
	}
	s.AddScene(server.Scene{Files: []server.File{{Path: known, Size: int64(len(data)), Oshash: hash, Duration: 60}}}, "", nil, nil)
}

// tree lists the files under dir, a folder of the world, one a line.
// tree lists the files below dir, all but the run markers.
func (w *world) tree(dir string) string {
	w.t.Helper()
	var out []string
	root := path.Join(w.dir, dir)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != markerName {
			out = append(out, strings.TrimPrefix(filepath.ToSlash(p), root+"/"))
		}
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		w.t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

// set changes the config: old must be in it.
func (w *world) set(old, now string) {
	w.t.Helper()
	data, err := os.ReadFile(w.config)
	if err != nil {
		w.t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		w.t.Fatalf("the config has no %q", old)
	}
	w.write("config.yaml", strings.Replace(string(data), old, now, 1))
}

func (w *world) start(ctx context.Context, out io.Writer, args ...string) error {
	cmd := NewRootCmd("test", "", "")
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetArgs(append([]string{"-c", w.config}, args...))
	return cmd.ExecuteContext(ctx)
}

// ok runs the command, which must succeed and say each of want.
func (w *world) ok(args []string, want ...string) string {
	w.t.Helper()
	var out bytes.Buffer
	if err := w.start(context.Background(), &out, args...); err != nil {
		w.t.Fatalf("%v: %v\n%s", args, err, &out)
	}
	w.says(args, out.String(), want...)
	return out.String()
}

// fails runs the command, which must fail with an error that says want.
func (w *world) fails(args []string, want string) string {
	w.t.Helper()
	var out bytes.Buffer
	err := w.start(context.Background(), &out, args...)
	if err == nil || !strings.Contains(err.Error(), want) {
		w.t.Fatalf("%v: %v, want %q\n%s", args, err, want, &out)
	}
	return out.String()
}

func (w *world) says(args []string, out string, want ...string) {
	w.t.Helper()
	for _, s := range want {
		if !strings.Contains(out, s) {
			w.t.Errorf("%v does not say %q:\n%s", args, s, out)
		}
	}
}

// cutter ends a command's context, or does whatever else then does, once
// the command's output says on.
type cutter struct {
	bytes.Buffer
	on   string
	then func()
}

func (c *cutter) Write(p []byte) (int, error) {
	n, err := c.Buffer.Write(p)
	if c.then != nil && strings.Contains(c.String(), c.on) {
		c.then()
		c.then = nil
	}
	return n, err
}

// cut runs the command and cuts it, as Ctrl-C would, once it says on.
func (w *world) cut(on string, args []string, want string) {
	w.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := &cutter{on: on, then: cancel}
	if err := w.start(ctx, out, args...); err == nil || !strings.Contains(err.Error(), want) {
		w.t.Fatalf("%v cut at %q: %v, want %q\n%s", args, on, err, want, out)
	}
}

func words(s string) []string { return strings.Fields(s) }
