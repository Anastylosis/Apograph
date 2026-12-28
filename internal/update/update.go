// Package update asks GitHub for the latest Apograph release. It only
// tells; nothing is downloaded.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
)

// Page is where a release is downloaded from.
const Page = "https://github.com/Anastylosis/Apograph/releases/latest"

const timeout = 5 * time.Second

// API is a var for tests.
var API = "https://api.github.com/repos/Anastylosis/Apograph/releases/latest"

type Release struct {
	Tag string
	// Note is the message of the release's tag, if it has one.
	Note string
}

// Latest makes one request, which tells GitHub only the version asking.
func Latest(ctx context.Context, version string) (Release, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, API, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "apograph/"+version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Release{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return Release{}, errors.New("GitHub shows no release")
	default:
		return Release{}, fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var got struct {
		Tag  string `json:"tag_name"`
		Body string `json:"body"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&got); err != nil {
		return Release{}, fmt.Errorf("GitHub's answer: %w", err)
	}
	tag := printable(strings.TrimSpace(got.Tag))
	if tag == "" {
		return Release{}, errors.New("GitHub named no release")
	}
	return Release{Tag: tag, Note: note(got.Body)}, nil
}

// note is the quote a release page opens with: the release workflow puts
// the tag's message there, its first line in bold.
func note(body string) string {
	var quoted []string
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" && len(quoted) == 0 {
			continue
		}
		rest, ok := strings.CutPrefix(line, ">")
		if !ok {
			break
		}
		quoted = append(quoted, strings.TrimSpace(rest))
	}
	if len(quoted) == 0 {
		return ""
	}
	quoted[0] = strings.TrimSuffix(strings.TrimPrefix(quoted[0], "**"), "**")
	return printable(strings.TrimSpace(strings.Join(quoted, "\n")))
}

// printable drops what a terminal would act on instead of showing.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || !unicode.IsControl(r) {
			return r
		}
		return -1
	}, s)
}
