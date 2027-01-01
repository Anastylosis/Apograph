package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	covego "github.com/Anastylosis/cove-go"
	stashgo "github.com/Anastylosis/stash-go"
	sbox "github.com/Anastylosis/stashbox-go"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/cove"
	"github.com/Anastylosis/Apograph/internal/server/stash"
	"github.com/Anastylosis/shared/jobs"
)

// The codes of failed calls and jobs. They are fixed words, set apart from
// the message, so no redaction can touch them.
const (
	codeInvalid     = "invalid_args"
	codeConfig      = "config"
	codeNotFound    = "not_found"
	codeBusy        = "busy"
	codeLogin       = "login"
	codeServer      = "server_unavailable"
	codeHost        = "host_unavailable"
	codeList        = "list_unavailable"
	codeBox         = "stash_box_unavailable"
	codeInterrupted = "interrupted"
	codeFailed      = "failed"
	codeInternal    = "internal"
	codePreview     = "preview_gone"
	codeUnfinished  = "unfinished_run"
	codeChanged     = "changed"
)

// mcpError is a failure as the AI sees it: a stable code and a message.
type mcpError struct {
	Code    string `json:"code" names:"none"`
	Message string `json:"message" names:"none"`
}

func (e *mcpError) Error() string {
	b, _ := json.Marshal(e)
	return string(b)
}

// mcpInvalid's message must not quote what the AI or a server said.
func mcpInvalid(format string, args ...any) error {
	return &mcpError{Code: codeInvalid, Message: fmt.Sprintf(format, args...)}
}

// coded is a failure with its code and what may be said of it in any case;
// the cause is added only when names may be shown.
type coded struct {
	code, say string
	err       error
}

func (e *coded) Error() string { return e.say + ": " + e.err.Error() }
func (e *coded) Unwrap() error { return e.err }

func (m *mcpServer) explain(err error) *mcpError {
	if err == nil {
		return nil
	}
	var p *jobs.PanicError
	if errors.As(err, &p) {
		return errInternal
	}
	var e *mcpError
	if errors.As(err, &e) {
		return e
	}
	c := &coded{code: codeFailed, say: "it failed", err: err}
	_ = errors.As(err, &c)
	if errors.Is(err, context.Canceled) {
		return &mcpError{Code: codeInterrupted, Message: "it was stopped before it was done"}
	}
	out := &mcpError{Code: c.code, Message: c.say}
	switch {
	case errors.Is(err, stash.ErrUnauthorized), errors.Is(err, cove.ErrUnauthorized), errors.Is(err, config.ErrNoCredentials):
		return &mcpError{Code: codeLogin, Message: c.say + ": its login is missing or refused; the person has to correct the credentials in Apograph's config"}
	case errors.Is(err, server.ErrNotFound):
		return &mcpError{Code: codeNotFound, Message: "that library has no performer, studio or scene of this name or id"}
	case !m.showNames:
		out.Message += "; the reason may hold a name, so it is not shown here. The apograph command shows it in a terminal"
	default:
		out.Message += ": " + m.cause(c.err)
	}
	return out
}

// cause is an error's text for the AI. What a server sent with an HTTP error
// is left out: the client libraries cut it, maybe through a key it echoed.
func (m *mcpServer) cause(err error) string {
	status := 0
	var sh *stashgo.HTTPError
	var ch *covego.HTTPError
	var bh *sbox.HTTPError
	switch {
	case errors.As(err, &sh):
		status = sh.StatusCode
	case errors.As(err, &ch):
		status = ch.StatusCode
	case errors.As(err, &bh):
		status = bh.StatusCode
	case errors.Is(err, context.DeadlineExceeded):
		return "no answer in time"
	}
	if status != 0 {
		return fmt.Sprintf("the server answered HTTP %d %s", status, http.StatusText(status))
	}
	return m.text(err.Error(), 2*mcpText)
}

func (m *mcpServer) panicked(p any) error {
	m.tellPanic(p)
	return errInternal
}

func (m *mcpServer) tellPanic(p any) {
	what := m.text(fmt.Sprint(p), mcpText)
	if !m.showNames {
		what = "(shown with --show-names)"
	}
	_, _ = fmt.Fprintf(m.stderr, "apograph mcp: panic: %s\n", what)
}

var errInternal = &mcpError{Code: codeInternal, Message: "it failed unexpectedly"}
