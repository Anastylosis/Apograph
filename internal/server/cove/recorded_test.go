package cove

import (
	"context"
	"net/http"
	"testing"

	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/servertest"
)

const recording = "testdata/recorded.json"

func opener(user, password string) servertest.Open {
	return func(ctx context.Context, base string, hc *http.Client) (server.Server, error) {
		return Open(ctx, Options{URL: base, Username: user, Password: password, HTTP: hc})
	}
}

func TestRecorded(t *testing.T) { servertest.Replay(t, recording, opener("user", "password")) }
