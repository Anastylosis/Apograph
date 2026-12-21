package files

import (
	"path"
	"regexp"
	"sort"
	"strings"
)

var subtitle = regexp.MustCompile(`(?i)^(?:[a-z]{2,3}(?:[-_][a-z]{2,4})?\.)?(?:srt|vtt|ass|ssa)$`)

// Sidecars returns the suffixes ("srt", "en.vtt") of the subtitle files
// among entries that are named after video: video's name without its
// extension, a dot, then an optional language and the subtitle extension.
func Sidecars(entries []Info, video string) []string {
	base := path.Base(video)
	stem := strings.TrimSuffix(base, path.Ext(base)) + "."
	var out []string
	for _, e := range entries {
		if e.IsDir || e.Name == base || !strings.HasPrefix(e.Name, stem) {
			continue
		}
		if suffix := e.Name[len(stem):]; subtitle.MatchString(suffix) {
			out = append(out, suffix)
		}
	}
	sort.Strings(out)
	return out
}

// WithSuffix is video's path with its extension replaced by suffix.
func WithSuffix(video, suffix string) string {
	return strings.TrimSuffix(video, path.Ext(video)) + "." + suffix
}
