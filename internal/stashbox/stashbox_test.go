package stashbox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDurations(t *testing.T) {
	known := map[string]int{"a": 600, "c": 0}
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("ApiKey") != "k" {
			t.Error("no api key")
		}
		var req struct {
			Query     string
			Variables map[string]string
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		data := map[string]any{}
		for v, id := range req.Variables {
			alias := "s" + strings.TrimPrefix(v, "i")
			if d, ok := known[id]; ok {
				data[alias] = map[string]any{"duration": d}
			} else {
				data[alias] = nil
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()

	ids := []string{"a", "b", "c"}
	for i := range 60 {
		ids = append(ids, fmt.Sprintf("x%d", i))
	}
	got, err := (&Client{Endpoint: srv.URL, APIKey: "k"}).Durations(context.Background(), ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["a"] != 600 || requests != 2 {
		t.Fatalf("%v after %d requests", got, requests)
	}
}

func TestErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"errors":[{"message":"Not authorized"}]}`))
	}))
	defer srv.Close()
	if _, err := (&Client{Endpoint: srv.URL}).Durations(context.Background(), []string{"a"}); err == nil || !strings.Contains(err.Error(), "Not authorized") {
		t.Fatal(err)
	}
}
