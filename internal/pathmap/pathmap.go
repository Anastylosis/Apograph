// Package pathmap translates between the paths a media server reports (often
// from inside a container) and the paths on the host that holds the files.
// Both sides are POSIX: the hosts are NASes reached over SSH.
package pathmap

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

type rule struct{ server, host string }

// Map holds server -> host prefix rules. The longest matching prefix wins in
// each direction. A path no rule covers is the same on both sides.
type Map struct {
	toHost   []rule
	toServer []rule
}

// New builds a Map from server-prefix -> host-prefix pairs.
func New(rules map[string]string) (*Map, error) {
	m := &Map{}
	for s, h := range rules {
		s, h = clean(s), clean(h)
		if !path.IsAbs(s) || !path.IsAbs(h) {
			return nil, fmt.Errorf("pathmap: %q -> %q: both sides must be absolute", s, h)
		}
		m.toHost = append(m.toHost, rule{s, h})
	}
	m.toServer = append([]rule(nil), m.toHost...)
	sort.Slice(m.toHost, func(i, j int) bool { return longer(m.toHost[i].server, m.toHost[j].server) })
	sort.Slice(m.toServer, func(i, j int) bool { return longer(m.toServer[i].host, m.toServer[j].host) })
	return m, nil
}

func longer(a, b string) bool {
	if len(a) != len(b) {
		return len(a) > len(b)
	}
	return a < b
}

func clean(p string) string { return path.Clean(p) }

func join(prefix, rest string) string {
	if prefix == "/" && rest != "" {
		return rest
	}
	return prefix + rest
}

// ToHost maps a server path to the host path.
func (m *Map) ToHost(p string) string {
	for _, r := range m.toHost {
		if rest, ok := under(p, r.server); ok {
			return join(r.host, rest)
		}
	}
	return p
}

// ToServer maps a host path to the server path.
func (m *Map) ToServer(p string) string {
	for _, r := range m.toServer {
		if rest, ok := under(p, r.host); ok {
			return join(r.server, rest)
		}
	}
	return p
}

// under reports whether p is prefix or inside it, and returns the rest
// with its leading slash. "/media2" is not under "/media".
func under(p, prefix string) (string, bool) {
	if prefix == "/" {
		return p, strings.HasPrefix(p, "/")
	}
	if p == prefix {
		return "", true
	}
	if strings.HasPrefix(p, prefix+"/") {
		return p[len(prefix):], true
	}
	return "", false
}

// Resolve maps a server path to the host and also returns the server prefix
// that covered it; ok is false when no rule does.
func (m *Map) Resolve(p string) (prefix, host string, ok bool) {
	for _, r := range m.toHost {
		if rest, in := under(p, r.server); in {
			return r.server, join(r.host, rest), true
		}
	}
	return "", p, false
}
