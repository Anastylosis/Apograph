package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// Fill is the default file with some settings replaced, its comments kept.
// Settings are named by their path, as in "source.ssh.host".
func Fill(set map[string]any) ([]byte, error) {
	left := map[string]bool{}
	for k := range set {
		left[k] = true
	}
	var parents []string
	lines := strings.Split(string(defaultYAML), "\n")
	for i, line := range lines {
		body := strings.TrimLeft(line, " ")
		key, rest, ok := strings.Cut(body, ":")
		if !ok || strings.HasPrefix(body, "#") {
			continue
		}
		depth := (len(line) - len(body)) / 2
		parents = append(parents[:depth], key)
		path := strings.Join(parents, ".")
		if !left[path] {
			continue
		}
		delete(left, path)
		// JSON is YAML on one line.
		var value bytes.Buffer
		enc := json.NewEncoder(&value)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(set[path]); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		lines[i] = line[:len(line)-len(rest)] + " " + strings.TrimSpace(value.String())
		if j := strings.Index(rest, " #"); j >= 0 {
			lines[i] += "  " + rest[j+1:]
		}
	}
	for k := range left {
		return nil, fmt.Errorf("the default config has no %s", k)
	}
	out := []byte(strings.Join(lines, "\n"))
	if _, err := Parse(out); err != nil {
		return nil, err
	}
	return out, nil
}
