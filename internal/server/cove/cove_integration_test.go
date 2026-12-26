//go:build integration

package cove

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/Anastylosis/Apograph/internal/server/servertest"
)

func TestRig(t *testing.T) {
	url := os.Getenv("COVE_SRC_URL")
	if url == "" {
		t.Skip("COVE_SRC_URL not set; run dev/reset.sh and dev/test.sh")
	}
	ctx := context.Background()
	for name, o := range map[string]Options{
		"token": {URL: url, APIToken: os.Getenv("COVE_SRC_API_KEY")},
		"login": {URL: url, Username: os.Getenv("COVE_SRC_USER"), Password: os.Getenv("COVE_SRC_PASSWORD")},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := Open(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			info, err := s.Info(ctx)
			if err != nil || info.Scenes == 0 || info.Version != info.Tested {
				t.Fatalf("%+v %v", info, err)
			}
			f, ok, err := s.AnyFile(ctx)
			if err != nil || !ok || f.Oshash == "" || f.Size == 0 || f.Height == 0 {
				t.Fatalf("%+v %v %v", f, ok, err)
			}
		})
	}
	if _, err := Open(ctx, Options{URL: url}); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("no credentials: %v", err)
	}
}

func TestRecord(t *testing.T) {
	servertest.Record(t, recording, os.Getenv("COVE_DST_URL"), opener(os.Getenv("COVE_DST_USER"), os.Getenv("COVE_DST_PASSWORD")))
}
