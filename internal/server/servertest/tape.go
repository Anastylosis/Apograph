// Package servertest checks a server.Server backend offline, against what a
// real server answered when it was recorded on the rig (dev/README.md).
package servertest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
)

// ErrCut is what a Player answers from its cut on.
var ErrCut = errors.New("servertest: connection cut")

// exchange is one request and its answer. Data is a body that is not text.
type exchange struct {
	Request string `json:"request"`
	Status  int    `json:"status"`
	Type    string `json:"type,omitempty"`
	Body    string `json:"body,omitempty"`
	Data    []byte `json:"data,omitempty"`
}

// Player answers requests from a recording. The same request sent again
// gets the next answer it got then, and the last one from there on.
type Player struct {
	mu   sync.Mutex
	left map[string][]exchange
	n    int
	// Cut is the request, from 1, from which on every one fails; 0 is none.
	Cut int
	// Unknown is the first request the recording does not have.
	Unknown string
}

func Load(file string) (*Player, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var all []exchange
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	p := &Player{left: map[string][]exchange{}}
	for _, x := range all {
		p.left[x.Request] = append(p.left[x.Request], x)
	}
	return p, nil
}

// Requests is how many were sent.
func (p *Player) Requests() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.n
}

func (p *Player) RoundTrip(r *http.Request) (*http.Response, error) {
	key, err := describe(r)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n++
	if p.Cut > 0 && p.n >= p.Cut {
		return nil, ErrCut
	}
	queue := p.left[key]
	if len(queue) == 0 {
		if p.Unknown == "" {
			p.Unknown = key
		}
		return nil, errors.New("servertest: not in the recording: " + key)
	}
	if len(queue) > 1 {
		p.left[key] = queue[1:]
	}
	x := queue[0]
	body := x.Data
	if body == nil {
		body = []byte(x.Body)
	}
	return &http.Response{
		StatusCode: x.Status, Status: http.StatusText(x.Status), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {x.Type}}, Body: io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)), Request: r,
	}, nil
}

var (
	boundary = regexp.MustCompile(`\b[0-9a-f]{60}\b`)
	// cove-go sends a random one with each list, against Cove's cache.
	seed = regexp.MustCompile(`"seed":\d+`)
)

// describe names a request by what it asks: no host, no credentials, and
// none of what differs each time. It leaves r's body to be read again.
func describe(r *http.Request) (string, error) {
	u := url.URL{Path: r.URL.Path}
	q := r.URL.Query()
	for _, k := range []string{"_cg", "t", "apikey", "access_token"} {
		q.Del(k)
	}
	u.RawQuery = q.Encode()
	key := r.Method + " " + u.String()
	if r.Body == nil || u.Path == "/api/auth/login" {
		return key, nil
	}
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		return "", err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	if len(body) > 0 {
		text := boundary.ReplaceAllString(strings.ToValidUTF8(string(body), "?"), "BOUNDARY")
		key += " " + seed.ReplaceAllString(text, `"seed":0`)
	}
	return key, nil
}
