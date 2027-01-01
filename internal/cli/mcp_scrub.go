package cli

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/shared/visible"
)

const hidden = "[hidden]"

// scrubber takes out of a text what must never leave the computer: keys and
// passwords from everything, and how the hosts are reached from errors and
// checks.
type scrubber struct {
	mu sync.RWMutex
	// secrets are replaced wherever they are, the longest first; words, too
	// short for that, only on their own.
	secrets []string
	words   []*regexp.Regexp
	// places are hosts, users and key files.
	places []*regexp.Regexp
	home   string
}

func add[T any](to []T, x T, text func(T) string) []T {
	if slices.ContainsFunc(to, func(y T) bool { return text(x) == text(y) }) {
		return to
	}
	return append(to, x)
}

func (s *scrubber) secret(values ...string) {
	for _, v := range values {
		for _, v := range []string{v, strings.TrimSpace(v)} {
			quoted := strconv.Quote(v)
			inJSON, _ := json.Marshal(v)
			for _, form := range []string{v, url.QueryEscape(v), url.PathEscape(v), quoted[1 : len(quoted)-1], string(inJSON[1 : len(inJSON)-1])} {
				switch {
				case strings.TrimSpace(form) == "":
				case len(form) < 4:
					// A password "a" would garble every text.
					s.words = add(s.words, regexp.MustCompile(`(^|[^\pL\pN])`+regexp.QuoteMeta(form)+`($|[^\pL\pN])`), (*regexp.Regexp).String)
				default:
					s.secrets = add(s.secrets, form, strings.Clone)
				}
			}
		}
	}
	slices.SortStableFunc(s.secrets, func(a, b string) int { return len(b) - len(a) })
}

// place hides text that stands on its own, not a folder of that name.
func (s *scrubber) place(text, more string) {
	if text == "" {
		return
	}
	re := regexp.MustCompile(`(?i)(^|[^\pL\pN./_-]|//)` + regexp.QuoteMeta(text) + more + `($|[^\pL\pN_-])`)
	s.places = add(s.places, re, (*regexp.Regexp).String)
}

func (s *scrubber) host(h string) { s.place(strings.Trim(h, "[]"), `(?:\.[\pL\pN-]+)*\]?(?::\d+)?`) }

func (s *scrubber) file(p string) {
	if p != "" {
		s.places = add(s.places, regexp.MustCompile(`()`+regexp.QuoteMeta(p)+`(?:\.pub)?()`), (*regexp.Regexp).String)
	}
}

// address learns the parts of a URL that are nobody's business. By hand:
// url.Parse refuses the ones that need it most.
func (s *scrubber) address(raw string) {
	_, rest, ok := strings.Cut(raw, "://")
	if !ok {
		rest = raw
	}
	if before, query, ok := strings.Cut(rest, "?"); ok {
		s.secret(query)
		if vs, err := url.ParseQuery(query); err == nil {
			for _, v := range vs {
				s.secret(v...)
			}
		}
		rest = before
	}
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		user, pass, _ := strings.Cut(rest[:at], ":")
		s.place(user, "")
		s.secret(pass)
		if plain, err := url.PathUnescape(pass); err == nil {
			s.secret(plain)
		}
		rest = rest[at+1:]
	}
	h, _, _ := strings.Cut(rest, "/")
	if i := strings.LastIndex(h, ":"); i >= 0 && !strings.HasSuffix(h, "]") {
		h = h[:i]
	}
	s.host(h)
}

// learnConfig learns what the config itself and the environment hold.
func (s *scrubber) learnConfig(cfg *config.Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		s.home = home
	}
	for _, side := range []config.Side{cfg.Source, cfg.Destination} {
		sv, h := side.Server, side.SSH
		s.secret(sv.APIKey, sv.Password, os.Getenv(sv.APIKeyEnv), os.Getenv(sv.PasswordEnv))
		s.address(sv.URL)
		s.place(sv.Username, "")
		s.host(h.Host)
		s.place(h.User, "")
		direct := h.Direct
		if i := strings.LastIndex(direct, ":"); i >= 0 && strings.Count(direct, ":") == 1 {
			direct = direct[:i]
		}
		s.host(direct)
		for _, f := range []string{sv.APIKeyFile, sv.PasswordFile, h.Key, h.KnownHosts} {
			s.file(f)
		}
	}
	s.file(cfg.Copy.Key)
	for _, b := range cfg.Identify.StashBoxes {
		s.secret(b.APIKey, os.Getenv(b.APIKeyEnv))
		s.file(config.ExpandHome(b.APIKeyFile))
		if _, rest, _ := strings.Cut(b.Endpoint, "://"); strings.ContainsAny(rest, "@?") {
			s.address(b.Endpoint)
		}
	}
}

// learnFiles learns the keys kept in files, as they are now. A file may be
// on a folder that does not answer, so it runs only where that is bounded.
func (s *scrubber) learnFiles(cfg *config.Config) {
	var found []string
	for _, side := range []config.Side{cfg.Source, cfg.Destination} {
		if c, err := side.Server.Credentials(); err == nil {
			found = append(found, c.APIKey, c.Password)
		}
	}
	for _, b := range cfg.Identify.StashBoxes {
		if k, err := b.Key(); err == nil {
			found = append(found, k)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.secret(found...)
}

func wipe(re *regexp.Regexp, t string) string {
	// Twice: a match takes the character that the next one starts with.
	for range 2 {
		t = re.ReplaceAllString(t, "${1}"+hidden+"${2}")
	}
	return t
}

// value is t without keys and passwords, for names and paths.
func (s *scrubber) value(t string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, x := range s.secrets {
		t = strings.ReplaceAll(t, x, hidden)
	}
	for _, re := range s.words {
		t = wipe(re, t)
	}
	return t
}

var (
	urlLogin = regexp.MustCompile(`://[^\s/"]*@`)
	urlQuery = regexp.MustCompile(`(://[^\s"?]*)\?[^\s"]*`)
	sshFile  = regexp.MustCompile(`[^\s"':]*[/\\]\.ssh[/\\][^\s"':]*`)
	hostKey  = regexp.MustCompile(`(?:SHA256|MD5):[A-Za-z0-9+/=:]+`)
	ipv4     = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b(?::\d+)?`)
	maybeV6  = regexp.MustCompile(`\[?[0-9A-Fa-f:]*:[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]*(?:%\w+)?(?:\](?::\d+)?)?`)
)

// all is value, also without what tells how a host is reached.
func (s *scrubber) all(t string) string {
	t = s.value(t)
	t = urlQuery.ReplaceAllString(urlLogin.ReplaceAllString(t, "://"), "$1")
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, re := range s.places {
		t = wipe(re, t)
	}
	if s.home != "" {
		t = strings.ReplaceAll(t, s.home, "~")
	}
	t = sshFile.ReplaceAllString(t, hidden)
	t = hostKey.ReplaceAllString(t, hidden)
	t = ipv4.ReplaceAllString(t, hidden)
	t = maybeV6.ReplaceAllStringFunc(t, func(x string) string {
		a := strings.TrimPrefix(x, "[")
		if i := strings.Index(a, "]"); i >= 0 {
			a = a[:i]
		}
		if _, err := netip.ParseAddr(strings.TrimRight(a, ".:")); err != nil {
			if _, err := netip.ParseAddr(a); err != nil {
				return x
			}
		}
		return hidden
	})
	return t
}

// text is an error or a check for the AI. It is cut only once it is clean:
// cut first, half a key could stay.
func (m *mcpServer) text(t string, most int) string {
	return clipText(strings.ReplaceAll(m.scrub.all(t), "\n", "; "), most)
}

// value is a name or a path for the AI.
func (m *mcpServer) value(t string, most int) string { return clipText(m.scrub.value(t), most) }

// clipText says when it leaves something out: a preview must not hide the
// end of a name.
func clipText(t string, most int) string {
	r := []rune(visible.Text(t))
	if len(r) <= most {
		return string(r)
	}
	return fmt.Sprintf("%s… (%d more characters)", string(r[:most]), len(r)-most)
}
