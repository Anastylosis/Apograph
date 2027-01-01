package steps

import (
	"path"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/Apograph/internal/files/local"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/memserver"
)

// A server that gives small files no oshash gets it from the copy on disk,
// and not for a copy that is another file.
func TestScanGivesSmallFilesTheirOshash(t *testing.T) {
	dst := fstest.TempDir(t)
	dstMap, _ := pathmap.New(map[string]string{"/media": dst})
	srv := memserver.New()
	srv.OnScan = func(s *memserver.Server, _ []string) error {
		for _, name := range []string{"good.mp4", "bad.mp4"} {
			s.AddScene(server.Scene{Files: []server.File{{Path: "/media/" + name, Size: 4096}}}, "", nil, nil)
		}
		return nil
	}
	env := &Env{Dst: srv, DstFS: local.FS{}, DstPaths: dstMap}
	good, bad := strings.Repeat("good", 1024), strings.Repeat("evil", 1024)
	put(t, path.Join(dst, "good.mp4"), good)
	put(t, path.Join(dst, "bad.mp4"), bad)
	item := func(name, data string) *Item {
		return &Item{Row: plan.Row{Dst: path.Join(dst, name), Size: 4096, Oshash: files.OshashBytes([]byte(data))}}
	}
	placed := []*Item{item("good.mp4", good), item("bad.mp4", strings.Repeat("what", 1024))}
	missing, err := Scan(ctx, env, placed)
	if err != nil || len(missing) != 1 || missing[0] != placed[1] {
		t.Fatalf("%+v %v", missing, err)
	}
	if found, _ := srv.ScenesByOshash(ctx, []string{placed[0].Oshash}); len(found) != 1 {
		t.Error("the server was not given the oshash")
	}
}
