package ssh

import "testing"

func TestQuote(t *testing.T) {
	got := Quote("rsync", "-a", "/v/Mom's (2020) & co.mp4", "", "user@host:/x")
	want := `rsync -a '/v/Mom'\''s (2020) & co.mp4' '' user@host:/x`
	if got != want {
		t.Fatalf("%s\n%s", got, want)
	}
}
