package stash

import (
	"context"
	"net/http"
	"testing"

	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/servertest"
)

const recording = "testdata/recorded.json"

func opener(key string) servertest.Open {
	return func(ctx context.Context, base string, hc *http.Client) (server.Server, error) {
		return Open(ctx, Options{URL: base, APIKey: key, HTTP: hc})
	}
}

func TestRecorded(t *testing.T) { servertest.Replay(t, recording, opener("key")) }
