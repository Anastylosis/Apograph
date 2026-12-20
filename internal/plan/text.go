package plan

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// These follow Python's str semantics, which the naming rules were first
// written in and the golden fixtures pin: casefold, isspace, isalnum,
// os.path.splitext and os.path.join.

var folder = cases.Fold()

// Fold is full Unicode case folding: how names are compared, as SMB
// clients compare them.
func Fold(s string) string { return folder.String(s) }

// isSpace is Python's str.isspace.
func isSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', 0x1c, 0x1d, 0x1e, 0x1f, ' ', 0x85, 0xa0,
		0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

const spaceClass = `[\t\n\v\f\r\x1c-\x1f \x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]`

var (
	colonRe  = regexp.MustCompile(spaceClass + `*:` + spaceClass + `*`)
	spacesRe = regexp.MustCompile(spaceClass + `+`)
)

// Key compares names ignoring case, accents and punctuation.
func Key(s string) string {
	s = norm.NFKD.String(Fold(s))
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var reserved = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true}

func init() {
	for i := '0'; i <= '9'; i++ {
		reserved["COM"+string(i)] = true
		reserved["LPT"+string(i)] = true
	}
}

// Clean makes s safe as a file or folder name on a NAS that is also served
// over SMB, so Windows rules apply.
func Clean(s string) string {
	s = norm.NFC.String(s)
	s = colonRe.ReplaceAllString(s, " - ")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\':
			return '-'
		case r == '"':
			return '\''
		case r == '<' || r == '>' || r == '|' || r == '?' || r == '*' || r < 0x20:
			return -1
		}
		return r
	}, s)
	s = strings.TrimFunc(spacesRe.ReplaceAllString(s, " "), isSpace)
	s = strings.TrimRight(s, ". ")
	first, _, _ := strings.Cut(s, ".")
	if reserved[strings.ToUpper(first)] {
		s = "_" + s
	}
	return s
}

// trimBytes cuts s to at most limit bytes on a character boundary.
func trimBytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return strings.TrimRight(strings.ToValidUTF8(s[:max(limit, 0)], ""), " -.")
}

// splitExt is Python's os.path.splitext on a base name.
func splitExt(base string) (string, string) {
	i := strings.LastIndexByte(base, '.')
	if i <= 0 || strings.Trim(base[:i], ".") == "" {
		return base, ""
	}
	return base[:i], base[i:]
}

// dirname is Python's posixpath.dirname.
func dirname(p string) string {
	head := p[:strings.LastIndexByte(p, '/')+1]
	if head != "" && strings.Trim(head, "/") != "" {
		head = strings.TrimRight(head, "/")
	}
	return head
}

func basename(p string) string { return p[strings.LastIndexByte(p, '/')+1:] }

// join is Python's posixpath.join.
func join(elem ...string) string {
	var p string
	for i, e := range elem {
		switch {
		case strings.HasPrefix(e, "/"):
			p = e
		case i == 0 || p == "" || strings.HasSuffix(p, "/"):
			p += e
		default:
			p += "/" + e
		}
	}
	return p
}

func isDigits(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return s != ""
}

var codeRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func goodCode(code string, maxLen int) bool {
	return code != "" && len(code) <= maxLen && strings.ContainsAny(code, "0123456789") && codeRe.MatchString(code)
}
