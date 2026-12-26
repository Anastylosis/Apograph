// Package stashbox reads from a stash-box (StashDB and the like) directly:
// only what Apograph needs that the media servers do not pass through.
package stashbox

import (
	"context"
	"net/http"
	"time"

	sbox "github.com/Anastylosis/stashbox-go"
)

type Client struct {
	Endpoint string
	APIKey   string
	HTTP     *http.Client
}

// Durations returns each scene's duration in seconds. Scenes the box does
// not know, or knows no duration for, are left out.
func (c *Client) Durations(ctx context.Context, ids []string) (map[string]int, error) {
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	box := sbox.NewClient(c.Endpoint, sbox.WithAPIKey(c.APIKey), sbox.WithHTTPClient(hc),
		sbox.WithUserAgent("apograph"), sbox.WithSceneFields(" id duration "))
	scenes, err := box.FindScenesByID(ctx, ids...)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for id, s := range scenes {
		if s.Duration > 0 {
			out[id] = s.Duration
		}
	}
	return out, nil
}
