//go:build integration

package stash

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/Anastylosis/Apograph/internal/server/servertest"
)

func TestRig(t *testing.T) {
	url := os.Getenv("STASH_SRC_URL")
	if url == "" {
		t.Skip("STASH_SRC_URL not set; run dev/reset.sh and dev/test.sh")
	}
	ctx := context.Background()
	for name, o := range map[string]Options{
		"api key": {URL: url, APIKey: os.Getenv("STASH_SRC_API_KEY")},
		"login":   {URL: url, Username: os.Getenv("STASH_SRC_USER"), Password: os.Getenv("STASH_SRC_PASSWORD")},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := Open(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			info, err := s.Info(ctx)
			if err != nil || info.Scenes == 0 || info.Problem != "" {
				t.Fatalf("%+v %v", info, err)
			}
			f, ok, err := s.AnyFile(ctx)
			if err != nil || !ok || f.Oshash == "" || f.Size == 0 || f.Height == 0 {
				t.Fatalf("%+v %v %v", f, ok, err)
			}
		})
	}
	for name, o := range map[string]Options{
		"no credentials": {URL: url},
		"wrong password": {URL: url, Username: "admin", Password: "wrong"},
	} {
		if _, err := Open(ctx, o); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRecord(t *testing.T) {
	servertest.Record(t, recording, os.Getenv("STASH_DST_URL"), opener(os.Getenv("STASH_DST_API_KEY")))
}
