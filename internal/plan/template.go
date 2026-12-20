package plan

import (
	"fmt"
	"slices"
	"strings"
)

// Tokens a template may use. Values are cleaned, except studio_path, which
// is one or two cleaned folders joined by "/".
var Tokens = []string{
	"studio_path", "studio", "brand", "parent",
	"date", "year", "month", "day",
	"performers", "title", "code",
}

// Template is a parsed naming template: folders separated by "/", the last
// segment the file name without extension. {token} is a value; <...> is
// left out when any token in it is empty.
type Template struct {
	src      string
	segments [][]piece
}

type piece struct {
	text     string
	token    string
	optional []piece
}

func ParseTemplate(src string) (*Template, error) {
	t := &Template{src: src}
	if strings.TrimSpace(src) == "" {
		return nil, fmt.Errorf("template is empty")
	}
	for _, seg := range strings.Split(src, "/") {
		ps, err := parsePieces(seg, false)
		if err != nil {
			return nil, fmt.Errorf("template %q: %w", src, err)
		}
		t.segments = append(t.segments, ps)
	}
	name := t.segments[len(t.segments)-1]
	if !hasToken(name) {
		return nil, fmt.Errorf("template %q: the file name needs at least one {token}", src)
	}
	return t, nil
}

func hasToken(ps []piece) bool {
	for _, p := range ps {
		if p.token != "" || hasToken(p.optional) {
			return true
		}
	}
	return false
}

// Uses reports whether the template names token anywhere.
func (t *Template) Uses(token string) bool {
	return strings.Contains(t.src, "{"+token+"}")
}

func (t *Template) String() string { return t.src }

func parsePieces(s string, inOptional bool) ([]piece, error) {
	var out []piece
	var lit strings.Builder
	flush := func() error {
		if lit.Len() == 0 {
			return nil
		}
		text := lit.String()
		if strings.ContainsAny(text, `\:"|?*`) {
			return fmt.Errorf("%q: not allowed in a file name", text)
		}
		out = append(out, piece{text: text})
		lit.Reset()
		return nil
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '{':
			end := strings.IndexByte(s[i:], '}')
			if end < 0 {
				return nil, fmt.Errorf("unclosed {")
			}
			name := s[i+1 : i+end]
			if !slices.Contains(Tokens, name) {
				return nil, fmt.Errorf("unknown token {%s}; known: %s", name, strings.Join(Tokens, ", "))
			}
			if err := flush(); err != nil {
				return nil, err
			}
			out = append(out, piece{token: name})
			i += end
		case '<':
			if inOptional {
				return nil, fmt.Errorf("<...> cannot nest")
			}
			end := strings.IndexByte(s[i:], '>')
			if end < 0 {
				return nil, fmt.Errorf("unclosed <")
			}
			inner, err := parsePieces(s[i+1:i+end], true)
			if err != nil {
				return nil, err
			}
			if !hasToken(inner) {
				return nil, fmt.Errorf("<%s> has no {token}", s[i+1:i+end])
			}
			if err := flush(); err != nil {
				return nil, err
			}
			out = append(out, piece{optional: inner})
			i += end
		case '}', '>':
			return nil, fmt.Errorf("unmatched %c", c)
		default:
			lit.WriteByte(c)
		}
	}
	return out, flush()
}

// Render returns the folders and the file name. Folders that come out
// empty are left out.
func (t *Template) Render(v map[string]string) (folders []string, name string) {
	for i, seg := range t.segments {
		s := render(seg, v)
		if i == len(t.segments)-1 {
			return folders, s
		}
		for _, f := range strings.Split(s, "/") {
			if f != "" {
				folders = append(folders, f)
			}
		}
	}
	return folders, name
}

func render(ps []piece, v map[string]string) string {
	var b strings.Builder
	for _, p := range ps {
		switch {
		case p.token != "":
			b.WriteString(v[p.token])
		case p.optional != nil:
			if allSet(p.optional, v) {
				b.WriteString(render(p.optional, v))
			}
		default:
			b.WriteString(p.text)
		}
	}
	return b.String()
}

func allSet(ps []piece, v map[string]string) bool {
	for _, p := range ps {
		if p.token != "" && v[p.token] == "" {
			return false
		}
	}
	return true
}
