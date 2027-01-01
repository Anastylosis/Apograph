package steps

import "testing"

func TestUnescapeRsyncNames(t *testing.T) {
	items := []*Item{{Rel: "a/Mañana.mp4", Sidecars: []Sidecar{{Rel: "a/Mañana.es.srt"}}}}
	for in, want := range map[string]string{
		`a/Ma\#303\#261ana.es.srt`: "a/Mañana.es.srt",
		`a/plain #1.mp4`:           "a/plain #1.mp4",
		`a/\#999 x.mp4`:            `a/\#999 x.mp4`,
	} {
		if got := unescape(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if !isSidecarLine(unescape(`a/Ma\#303\#261ana.es.srt`), items) || isSidecarLine(unescape(`a/Ma\#303\#261ana.mp4`), items) {
		t.Error("a subtitle with an accent counts as a video")
	}
}
