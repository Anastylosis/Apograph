package plan

import (
	"reflect"
	"testing"

	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/server"
)

func TestLinks(t *testing.T) {
	r := Rules{DestRoot: "/lib/videos", UnidentifiedDir: "_unidentified", ExcludeGenders: []string{"MALE"}, CodeMaxLen: 16, MaxNameBytes: 180}
	paths, _ := pathmap.New(map[string]string{"/media": "/lib"})
	st := &server.Studio{Name: "Example: Studio"}
	woman := server.Performer{Name: "Example Woman", Gender: "FEMALE"}
	man := server.Performer{Name: "Example Man", Gender: "MALE"}
	file := func(p string) []server.File { return []server.File{{Path: "/media/videos/" + p}} }
	scenes := []server.Scene{
		{Title: "One?", Date: "2020-01-01", Code: "AB-12", Studio: st, Performers: []server.Performer{woman, man}, Files: file("S/a.MP4")},
		{Title: "One?", Date: "2020-01-01", Studio: st, Performers: []server.Performer{woman}, Files: file("S/b.mkv")},
		{Title: "One?", Date: "2020-01-01", Studio: st, Performers: []server.Performer{woman}, Files: file("S/c.mkv")},
		{Title: "No date", Studio: st, Performers: []server.Performer{woman}, Files: file("S/d.mp4")},
		{Title: "Lost", Date: "2020-01-01", Studio: st, Performers: []server.Performer{woman}, Files: file("S/_unidentified/e.mp4")},
		{Title: "Elsewhere", Date: "2020-01-01", Studio: st, Performers: []server.Performer{woman}, Files: []server.File{{Path: "/other/f.mp4"}}},
	}
	got := Links(r, paths, "/lib/performers", scenes)
	want := map[string]string{
		"/lib/performers/Example Woman/Example - Studio/2020-01-01 - One [AB-12].mp4": "/lib/videos/S/a.MP4",
		"/lib/performers/Example Woman/Example - Studio/2020-01-01 - One.mkv":         "/lib/videos/S/b.mkv",
		"/lib/performers/Example Woman/Example - Studio/2020-01-01 - One (2).mkv":     "/lib/videos/S/c.mkv",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}
