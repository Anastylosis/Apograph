package ssh

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/Anastylosis/Apograph/internal/files"
)

var _ files.Grouper = (*Host)(nil)

// groupHelpers are the shell functions a group's script calls. Each prints
// one line: the act's number, what became of it, and why.
//
//	ok     done
//	exist  To is taken; nothing changed
//	gone   From is not there; nothing changed
//	no     failed; nothing changed
//	half   moved, but From could not be removed
//	part   a file that may be incomplete
const groupHelpers = `
say() { printf '%s %s ' "$1" "$2"; printf '%s' "$3" | tr '\n' ' '; echo; }
free() { if [ -e "$2" ] || [ -L "$2" ]; then say "$1" exist; return 1; fi; }
room() { [ -d "$2" ] || e=$(mkdir -p "$2" 2>&1) || { say "$1" no "$e"; return 1; }; }
join() {
	free "$1" "$4" || return 1
	if [ ! -e "$2" ] && [ ! -L "$2" ]; then say "$1" gone; return 1; fi
	room "$1" "$3" || return 1
	e=$(ln "$2" "$4" 2>&1) || { say "$1" no "$e"; return 1; }
}
link() { join "$@" && say "$1" ok; }
move() {
	join "$@" || return
	e=$(rm -f "$2" 2>&1) || { say "$1" half "$e"; return; }
	say "$1" ok
}
write() {
	free "$1" "$3" && room "$1" "$2" || return
	e=$( (set -C; printf '%s' "$4" >"$3") 2>&1) || { say "$1" part "$e"; return; }
	say "$1" ok
}
remove() {
	if [ ! -e "$2" ] && [ ! -L "$2" ]; then say "$1" gone; return; fi
	e=$(rm -f "$2" 2>&1) || { say "$1" no "$e"; return; }
	say "$1" ok
}
prune() { e=$(rmdir "$2" 2>&1) || { say "$1" no "$e"; return; }; say "$1" ok; }
`

// groupScript is the script carrying out acts. They sit in a function, so a
// script cut short in transit runs none of them.
func groupScript(acts []files.Act) (string, error) {
	var b strings.Builder
	b.WriteString(groupHelpers + "acts() {\n")
	for i, a := range acts {
		argv := []string{string(a.Op), strconv.Itoa(i)}
		switch a.Op {
		case files.ActMove, files.ActLink:
			argv = append(argv, a.From, path.Dir(a.To), a.To)
		case files.ActWrite:
			argv = append(argv, path.Dir(a.To), a.To, string(a.Data))
		case files.ActRemove, files.ActPrune:
			argv = append(argv, a.From)
		default:
			return "", fmt.Errorf("ssh: unknown act %q", a.Op)
		}
		for _, p := range []string{a.From, a.To} {
			// A leading dash would read as an option.
			if p != "" && !path.IsAbs(p) {
				return "", fmt.Errorf("ssh: %s is not an absolute path", p)
			}
		}
		b.WriteString(Quote(argv...) + "\n")
	}
	b.WriteString("}\nacts\nexit 0\n")
	return b.String(), nil
}

// Group runs acts as one shell script on the host. The script stops when
// the context ends or the connection goes; the acts it had not reported by
// then have ErrHalfDone, since some may have been carried out.
func (h *Host) Group(ctx context.Context, acts []files.Act) []error {
	errs := make([]error, len(acts))
	all := func(err error) []error {
		for i := range errs {
			errs[i] = errors.Join(files.ErrNotDone, err)
		}
		return errs
	}
	if len(acts) == 0 {
		return errs
	}
	script, err := groupScript(acts)
	if err != nil {
		return all(err)
	}
	if err := h.conn.Ready(ctx); err != nil {
		return all(err)
	}
	told := make([]bool, len(acts))
	err = h.Stream(ctx, strings.NewReader(script), func(line string) {
		n, rest, _ := strings.Cut(line, " ")
		i, err := strconv.Atoi(n)
		if err != nil || i < 0 || i >= len(acts) {
			return
		}
		what, why, _ := strings.Cut(rest, " ")
		told[i], errs[i] = true, outcome(acts[i], what, strings.TrimSpace(why))
	}, "sh")
	if err == nil {
		err = errors.New("the host did not say what became of it")
	}
	for i := range errs {
		if !told[i] {
			errs[i] = fmt.Errorf("%s %s: %w", acts[i].Op, acts[i].From+acts[i].To, errors.Join(files.ErrHalfDone, err))
		}
	}
	return errs
}

func outcome(a files.Act, what, why string) error {
	switch what {
	case "ok":
		return nil
	case "exist":
		return fmt.Errorf("%s: %w", a.To, errors.Join(files.ErrNotDone, files.ErrExist))
	case "gone":
		return fmt.Errorf("%s %s: %w", a.Op, a.From, errors.Join(files.ErrNotDone, files.ErrNotExist))
	case "half":
		return fmt.Errorf("files: %s is linked at %s but not removed: %w: %s", a.From, a.To, files.ErrHalfDone, why)
	case "no":
		return fmt.Errorf("%s: %w: %s", a.Op, files.ErrNotDone, why)
	}
	return fmt.Errorf("%s %s: %s", a.Op, a.To, why)
}
