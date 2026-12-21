package files

import (
	"reflect"
	"testing"
)

func TestSidecars(t *testing.T) {
	var entries []Info
	for _, n := range []string{
		"scene one.mp4", "scene one.srt", "scene one.en.srt", "scene one.pt-BR.vtt", "scene one.EN.ASS",
		"scene one.nfo", "scene one.part2.srt", "scene one.mp4.srt", "scene one 2.srt", "scene.srt", "scene one.english.srt",
	} {
		entries = append(entries, Info{Name: n})
	}
	entries = append(entries, Info{Name: "scene one.ssa", IsDir: true})
	got := Sidecars(entries, "/v/scene one.mp4")
	want := []string{"EN.ASS", "en.srt", "pt-BR.vtt", "srt"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := WithSuffix("/a/b.c/Name.mkv", "en.srt"); got != "/a/b.c/Name.en.srt" {
		t.Error(got)
	}
}
