// Package stashbox reads from a stash-box (StashDB and the like) directly:
// only what Apograph needs that the media servers do not pass through.
package stashbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	Endpoint string
	APIKey   string
	HTTP     *http.Client
}

const batch = 50

type gqlError struct {
	Message string `json:"message"`
}

// Durations returns each scene's duration in seconds. Scenes the box does
// not know, or knows no duration for, are left out.
func (c *Client) Durations(ctx context.Context, ids []string) (map[string]int, error) {
	out := map[string]int{}
	for start := 0; start < len(ids); start += batch {
		chunk := ids[start:min(start+batch, len(ids))]
		var q strings.Builder
		q.WriteString("query(")
		vars := map[string]any{}
		for i := range chunk {
			if i > 0 {
				q.WriteString(", ")
			}
			fmt.Fprintf(&q, "$i%d: ID!", i)
			vars[fmt.Sprintf("i%d", i)] = chunk[i]
		}
		q.WriteString(") {")
		for i := range chunk {
			fmt.Fprintf(&q, " s%d: findScene(id: $i%d) { duration }", i, i)
		}
		q.WriteString(" }")
		var data map[string]*struct {
			Duration *int `json:"duration"`
		}
		if err := c.do(ctx, q.String(), vars, &data); err != nil {
			return nil, err
		}
		for i, id := range chunk {
			if s := data[fmt.Sprintf("s%d", i)]; s != nil && s.Duration != nil && *s.Duration > 0 {
				out[id] = *s.Duration
			}
		}
	}
	return out, nil
}

func (c *Client) do(ctx context.Context, query string, vars map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("ApiKey", c.APIKey)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("stash-box %s: %w", c.Endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("stash-box %s: HTTP %d: %.200s", c.Endpoint, resp.StatusCode, raw)
	}
	var r struct {
		Data   json.RawMessage `json:"data"`
		Errors []gqlError      `json:"errors"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("stash-box %s: %w", c.Endpoint, err)
	}
	if len(r.Errors) > 0 {
		return fmt.Errorf("stash-box %s: %s", c.Endpoint, r.Errors[0].Message)
	}
	return json.Unmarshal(r.Data, out)
}
