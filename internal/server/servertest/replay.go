package servertest

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"

	"github.com/Anastylosis/Apograph/internal/server"
)

// Open connects a backend to the server at base through hc.
type Open func(ctx context.Context, base string, hc *http.Client) (server.Server, error)

// Replay runs the scenario against a recording, then again with the
// connection cut at each request in turn: every cut must come back as an
// error, for a step that misses one would carry on with half an answer.
func Replay(t *testing.T, file string, open Open) {
	t.Helper()
	run := func(t *testing.T, cut int) (p *Player, err error) {
		p, err = Load(file)
		if err != nil {
			t.Fatal(err)
		}
		p.Cut = cut
		// Waiting for a job takes no time in a bubble.
		synctest.Test(t, func(t *testing.T) {
			hc := &http.Client{Transport: p}
			var s server.Server
			if s, err = open(t.Context(), "http://server.test", hc); err == nil {
				err = Scenario(t.Context(), s, func(string) error { return nil })
			}
		})
		return p, err
	}
	whole, err := run(t, 0)
	if err != nil {
		t.Fatalf("%v\nfirst request not in the recording: %s", err, whole.Unknown)
	}
	if whole.Requests() == 0 {
		t.Fatal("no requests")
	}
	for n := 1; n <= whole.Requests(); n++ {
		if _, err := run(t, n); !errors.Is(err, ErrCut) {
			t.Errorf("cut at request %d of %d: %v", n, whole.Requests(), err)
		}
	}
}
