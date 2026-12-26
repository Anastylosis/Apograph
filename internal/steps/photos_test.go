package steps

import (
	"archive/zip"
	"os"
	"path"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/server/memserver"
)

func putZip(t *testing.T, p string, names ...string) {
	t.Helper()
	if err := os.MkdirAll(path.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, n := range names {
		w, err := z.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("data of " + n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPhotos(t *testing.T) {
	src, dst, jdir := fstest.TempDir(t), fstest.TempDir(t), fstest.TempDir(t)
	videos := path.Join(src, "Videos")
	putZip(t, path.Join(videos, "Example Woman", "set.zip"), "01.jpg", "02.JPG")
	putZip(t, path.Join(videos, "Example Woman", "again", "set.zip"), "01.jpg", "02.JPG")
	putZip(t, path.Join(videos, "Example Woman", "more", "set.zip"), "01.png")
	putZip(t, path.Join(videos, "Example Woman", "book.zip"), "book.pdf")
	putZip(t, path.Join(videos, "Example Woman", "@Recycle", "old.zip"), "x.jpg")
	put(t, path.Join(videos, "Example Woman", "broken.cbz"), "not a zip")
	putZip(t, path.Join(videos, "Example Studio", "s.cbz"), "a.webp")
	photos := path.Join(dst, "photos")
	putZip(t, path.Join(photos, "Example Studio", "s.cbz"), "a.webp")

	dstMap, _ := pathmap.New(map[string]string{"/media": dst})
	srv := memserver.New()
	env := &Env{SrcFS: &fakeRsync{}, DstFS: &fakeRsync{}, Dst: srv, DstPaths: dstMap, Staging: path.Join(dst, "incoming"), Streams: 1}
	owners := []PhotoOwner{{Name: "Example Woman", Performer: true}, {Name: "Example Studio"}, {Name: "Example Nobody", Performer: true}}
	p, err := PlanPhotos(ctx, env, []string{videos}, photos, owners)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 2 || p.Present != 1 || p.NoImages != 2 {
		t.Fatalf("plan: %+v", p)
	}
	if p.Items[0].Dst != path.Join(photos, "Example Woman", "set.zip") || p.Items[1].Dst != path.Join(photos, "Example Woman", "set (2).zip") {
		t.Fatalf("names: %s, %s", p.Items[0].Dst, p.Items[1].Dst)
	}
	if env.Journal, err = journalFor(t, jdir); err != nil {
		t.Fatal(err)
	}
	done, err := Photos(ctx, env, p)
	if err != nil || done.Placed != 2 {
		t.Fatalf("%+v %v", done, err)
	}
	if !present(path.Join(photos, "Example Woman", "set.zip")) || present(path.Join(dst, "incoming", "Example Woman")) {
		t.Fatal("not placed, or staging left")
	}
	if len(srv.Scanned) != 1 || srv.Scanned[0][0] != "/media/photos/Example Woman" ||
		len(srv.Tagged) != 1 || srv.Tagged[0] != [3]string{"/media/photos/Example Woman", "Example Woman", ""} {
		t.Fatalf("scanned %v tagged %v", srv.Scanned, srv.Tagged)
	}
	_ = env.Journal.Finish()
	again, err := PlanPhotos(ctx, env, []string{videos}, photos, owners)
	if err != nil || len(again.Items) != 0 || again.Present != 3 {
		t.Fatalf("again %+v %v", again, err)
	}
}

func journalFor(t *testing.T, dir string) (*journal.Journal, error) {
	t.Helper()
	return journal.Open(dir, "test")
}
