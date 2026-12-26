package servertest

import (
	"io"
	"net/http"
	"strings"
	"sync"
)

// Answers is a server made of canned answers: the first whose When is in the
// request, as a recording would describe it, wins.
type Answers struct {
	List []Answer

	mu sync.Mutex
	// Asked are the requests so far.
	Asked []string
}

type Answer struct {
	When   string
	Status int // 200 if 0
	Body   string
	Cookie string
}

func (a *Answers) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	key, err := describe(r)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Asked = append(a.Asked, key)
	resp := &http.Response{StatusCode: http.StatusTeapot, Header: http.Header{"Content-Type": {"application/json"}}, Request: r}
	body := ""
	for _, x := range a.List {
		if strings.Contains(key, x.When) {
			resp.StatusCode, body = max(x.Status, http.StatusOK), x.Body
			if x.Cookie != "" {
				resp.Header.Set("Set-Cookie", x.Cookie)
			}
			break
		}
	}
	resp.Body = io.NopCloser(strings.NewReader(body))
	return resp, nil
}

// Count is how many requests had text in them.
func (a *Answers) Count(text string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, k := range a.Asked {
		if strings.Contains(k, text) {
			n++
		}
	}
	return n
}
