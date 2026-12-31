package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/steps"
)

// changeGroup is the group of mcp.allow each changing tool is in.
var changeGroup = map[string]string{
	toolListAdd: config.AllowList,
	toolRun:     config.AllowRun, toolUndo: config.AllowRun,
	toolReplan:  config.AllowRename,
	toolFlatten: config.AllowLibrary, toolLinks: config.AllowLibrary, toolUnmatch: config.AllowLibrary,
	toolRestore: config.AllowRestore,
}

// may says whether the person lets the AI use a changing tool.
func (m *mcpServer) may(tool string) bool {
	return slices.Contains(m.cfg.MCP.Allow, changeGroup[tool]) && !slices.Contains(m.disable, tool)
}

// changeTools are the changing tools the person allows, in order.
func (m *mcpServer) changeTools() []string {
	return slices.DeleteFunc(slices.Clone(mcpToolNames), func(t string) bool { return changeGroup[t] == "" || !m.may(t) })
}

// previewLife is how long a preview can be carried out.
const previewLife = time.Hour

// previews holds the newest preview for each changing tool, in memory only.
type previews struct {
	mu   sync.Mutex
	kept map[string]keptPreview // by the tool that carries it out
	now  func() time.Time       // tests move it on
}

type keptPreview struct {
	id    string
	made  time.Time
	value any
}

func (p *previews) time() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// put keeps value for tool, in place of an earlier one.
func (p *previews) put(tool string, value any) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.kept == nil {
		p.kept = map[string]keptPreview{}
	}
	id := strings.ToLower(rand.Text())
	p.kept[tool] = keptPreview{id: id, made: p.time(), value: value}
	return id
}

func (p *previews) drop(tool string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.kept, tool)
}

// get is the preview tool may carry out under id. take has it work once.
func (p *previews) get(tool, id string, take bool) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	k, ok := p.kept[tool]
	if ok && p.time().Sub(k.made) >= previewLife {
		delete(p.kept, tool)
		ok = false
	}
	if ok && k.id == id {
		if take {
			delete(p.kept, tool)
		}
		return k.value, nil
	}
	for other, k := range p.kept {
		if k.id == id && other != tool {
			return nil, mcpInvalid("that preview_id is for %s", other)
		}
	}
	return nil, &mcpError{Code: codePreview, Message: "no preview has that id any more: each works once, for an hour, and a newer one takes its place. Nothing was done; make a new preview and show it to the person"}
}

func (p *previews) alive(tool, id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	k, ok := p.kept[tool]
	return ok && k.id == id && p.time().Sub(k.made) < previewLife
}

type applyArgs struct {
	Preview string `json:"preview_id" jsonschema:"the id the preview gave"`
	Only    []int  `json:"only,omitempty" jsonschema:"carry out only the rows with these numbers; all of them when left out"`
}

type undoArgs struct {
	Preview string `json:"preview_id" jsonschema:"the id preview_undo gave"`
}

// mcpNext is how a preview goes on: the id for the tool that carries it
// out, or what the person can do instead.
type mcpNext struct {
	Preview string `json:"preview_id,omitempty" names:"none" jsonschema:"for the tool that carries this out; it works once, for an hour"`
	Command string `json:"command" names:"none" jsonschema:"the same dry run in a terminal, where the person sees every name. With --commit it carries it out"`
	Next    string `json:"next" names:"none"`
	// Blocked is why nothing can be carried out now.
	Blocked string   `json:"blocked,omitempty" names:"none"`
	Also    []string `json:"also,omitempty" names:"none" jsonschema:"what else happens, and what does not"`
	Undo    string   `json:"undo" names:"none" jsonschema:"how it can be taken back"`
}

// offer keeps a finished preview for tool, if the person lets the AI use it.
func (m *mcpServer) offer(tool string, value any, rows int, command string) mcpNext {
	n := mcpNext{Command: command}
	// Also when this one has nothing to carry out: only the newest counts.
	m.previews.drop(tool)
	if left, err := journal.Unfinished(m.cfg.Journal); tool != toolUndo && err == nil && len(left) > 0 {
		n.Blocked = "a run did not finish, or one is going on in a terminal. Until it is done, or undone (preview_undo shows how), nothing else can be carried out"
	}
	switch {
	case n.Blocked != "":
		return n.blocked("")
	case rows == 0:
		n.Next = "there is nothing to carry out"
	case slices.Contains(m.cfg.MCP.Allow, changeGroup[tool]) && !m.may(tool):
		n.Next = tool + " is left out with --disable. The person can run the command in a terminal, look at what it shows, and run it again with --commit"
	case !m.may(tool):
		n.Next = fmt.Sprintf("carrying this out is not allowed here. The person can run the command in a terminal, look at what it shows, and run it again with --commit. "+
			"Or, to let you do it, they add %q to mcp.allow in Apograph's config and restart the app", changeGroup[tool])
	default:
		n.Preview = m.previews.put(tool, value)
		n.Next = fmt.Sprintf("tell the person what would be done, all %d rows and what else happens, and call %s only after they say yes to this preview", rows, tool)
	}
	return n
}

// blocked is n when something stands in the way of carrying it out.
func (n mcpNext) blocked(why string) mcpNext {
	if why != "" && n.Blocked == "" {
		n.Blocked = why
	}
	if n.Blocked != "" {
		n.Preview, n.Next = "", "nothing can be carried out now: see blocked"
	}
	return n
}

// fresh drops an id that no longer works, so that nobody is told to use it.
func (m *mcpServer) fresh(tool string, n mcpNext) mcpNext {
	if n.Preview != "" && !m.previews.alive(tool, n.Preview) {
		n.Preview, n.Next = "", "this preview was carried out, is over an hour old, or a newer one took its place; make a new one to go on"
	}
	return n
}

// mcpApplied is what a changing job did.
type mcpApplied struct {
	Done    int `json:"done" jsonschema:"rows carried out"`
	Skipped int `json:"skipped" jsonschema:"rows left alone, as something had changed since the preview"`
	Failed  int `json:"failed" jsonschema:"rows that went wrong or were not reached"`
	// Errors are texts; their number is known in any case.
	ErrorCount int      `json:"errors,omitempty"`
	Errors     []string `json:"error_texts,omitempty" names:"hide"`
	Messages   []string `json:"messages,omitempty" names:"hide" jsonschema:"what the steps had to say"`
	// NeedsUndo is a run that was cut off with files moved.
	NeedsUndo bool         `json:"needs_undo,omitempty" jsonschema:"it was cut off with files moved: no other run starts until it is undone. preview_undo shows how"`
	Summary   []string     `json:"summary,omitempty" names:"none"`
	Report    string       `json:"report,omitempty" names:"hide" jsonschema:"a file on this computer with the details"`
	Rows      []mcpOutcome `json:"rows"`
}

type mcpOutcome struct {
	Row   int    `json:"row" jsonschema:"its number in the preview"`
	Scene string `json:"scene,omitempty" names:"none"`
	What  string `json:"what" names:"none" jsonschema:"done, changed (left alone: not as the preview showed it), failed, not_reached, or for a run: brought (copied, the original stays), moved (brought or there already, and the original is in quarantine), brought_original_kept (copied, but the original could not be verified and stays)"`
	Name  string `json:"name,omitempty" names:"hide" jsonschema:"the file or thing"`
	Now   string `json:"now,omitempty" names:"hide" jsonschema:"where it is now"`
	Why   string `json:"why,omitempty" names:"hide"`
}

const (
	outDone       = "done"
	outChanged    = "changed"
	outFailed     = "failed"
	outNotReached = "not_reached"
	outBrought    = "brought"
	outMoved      = "moved"
	outKept       = "brought_original_kept"
)

func (a *mcpApplied) add(o mcpOutcome) {
	switch o.What {
	case outChanged:
		a.Skipped++
	case outFailed, outNotReached:
		a.Failed++
	default:
		a.Done++
	}
	a.Rows = append(a.Rows, o)
}

func (a *mcpApplied) part(offset int, room *int) (*mcpApplied, int) {
	out, next := *a, 0
	if offset > 0 {
		out.Errors, out.Messages = nil, nil
	}
	out.Rows, next = part(a.Rows, offset, room)
	return &out, next
}

// mcpErrors is how many errors and messages an answer spells out.
const mcpErrors = 20

func (m *mcpServer) texts(all []string) []string {
	var out []string
	for i, t := range all {
		if i == mcpErrors {
			return append(out, fmt.Sprintf("and %d more", len(all)-i))
		}
		out = append(out, m.text(t, 2*mcpText))
	}
	return out
}

// applying carries a preview out as a job. work gets the preview, and which
// of its rows are wanted; what it puts into the result is told however it
// ends.
func applying[T any](ctx context.Context, m *mcpServer, req *mcp.CallToolRequest, tool, id string, only []int, rows func(T) int,
	work func(ctx context.Context, j *job, p T, wanted func(row int) bool, out *mcpApplied) error) (mcpJob, error) {
	if id == "" {
		return mcpJob{}, mcpInvalid("preview_id is missing; the preview gives it")
	}
	v, err := m.previews.get(tool, id, false)
	if err != nil {
		return mcpJob{}, err
	}
	p := v.(T)
	if only != nil && len(only) == 0 {
		return mcpJob{}, mcpInvalid("only is empty; leave it out for all rows")
	}
	for _, n := range only {
		if n < 1 || n > rows(p) {
			return mcpJob{}, mcpInvalid("only: the preview has the rows 1 to %d", rows(p))
		}
	}
	wanted := func(row int) bool { return only == nil || slices.Contains(only, row) }
	return m.begin(ctx, req, tool, true, func(ctx context.Context, j *job) error {
		// Taken only now that nothing else runs: a second call finds it gone.
		if _, err := m.previews.get(tool, id, true); err != nil {
			return err
		}
		out := &mcpApplied{Rows: []mcpOutcome{}}
		err := m.guarded(func() error { return work(ctx, j, p, wanted, out) })
		if j.journal != nil {
			// Harmless when it has ended; after a panic it still has the lock.
			j.journal.Abandon()
			_, gone := os.Stat(j.journal.Path())
			out.NeedsUndo = out.NeedsUndo || gone == nil
		}
		out.Messages = m.texts(j.messages())
		if err == nil || len(out.Rows) > 0 || out.NeedsUndo {
			j.mu.Lock()
			j.applied = out
			j.mu.Unlock()
		}
		return m.changeFailed(err)
	})
}

// changeFailed gives an error of a changing job its code.
func (m *mcpServer) changeFailed(err error) error {
	var known *coded
	var plain *mcpError
	var held *heldError
	switch {
	case err == nil, errors.As(err, &plain), errors.As(err, &known):
		return err
	case errors.Is(err, journal.ErrLocked):
		return &mcpError{Code: codeBusy, Message: "another apograph run is in progress on this computer; nothing was done. Try again once it is over, with a new preview"}
	case errors.Is(err, journal.ErrUnfinished):
		return &mcpError{Code: codeUnfinished, Message: "an earlier run did not finish, and nothing else starts until it is undone; nothing was done. preview_undo shows what an undo would do"}
	case errors.As(err, &held):
		return &coded{code: codeBusy, say: "a run from another computer, or one it never undid, holds the destination; nothing was done", err: err}
	case errors.Is(err, ssh.ErrDown):
		return &coded{code: codeHost, say: "a host stopped answering", err: err}
	}
	return &coded{code: codeFailed, say: "it did not go through", err: err}
}

// changing opens a host for a job that changes files. Unlike openHost's, the
// connection outlasts ctx: a job that is stopped still ends its journal.
func (m *mcpServer) changing(ctx context.Context, side string, s config.SSH) (files.FS, error) {
	fs, err := alone(ctx, m, "host "+side, mcpDial, func(ctx context.Context) (files.FS, error) {
		m.scrub.learnFiles(m.cfg)
		return dialFS(ctx, s)
	}, func(fs files.FS) { _ = fs.Close() })
	if err != nil {
		return nil, &coded{code: codeHost, say: "the " + side + " host cannot be reached over SSH", err: err}
	}
	return fs, nil
}

// changingEnv connects to both servers and both hosts, to change them.
func (m *mcpServer) changingEnv(ctx context.Context, j *job) (*steps.Env, func(), error) {
	env, err := newEnv(m.cfg)
	if err != nil {
		return nil, nil, &coded{code: codeConfig, say: "the config lacks something a run needs", err: err}
	}
	if env.Durations, err = m.durations(ctx, j); err != nil {
		return nil, nil, err
	}
	j.step("connecting", 0, 0)
	if env.Src, err = m.openServer(ctx, "source", mcpDial); err != nil {
		return nil, nil, err
	}
	if env.Dst, err = m.openServer(ctx, "destination", mcpDial); err != nil {
		return nil, nil, err
	}
	srcFS, err := m.changing(ctx, "source", m.cfg.Source.SSH)
	if err != nil {
		return nil, nil, err
	}
	streamer, ok := srcFS.(files.Streamer)
	if !ok {
		_ = srcFS.Close()
		return nil, nil, errors.New("the source host cannot run rsync")
	}
	env.SrcFS = streamer
	dstFS, err := m.changing(ctx, "destination", m.cfg.Destination.SSH)
	if err != nil {
		_ = srcFS.Close()
		return nil, nil, err
	}
	env.DstFS = dstFS
	env.Log = &jobLog{j: j}
	return env, func() { _ = dstFS.Close(); _ = srcFS.Close() }, nil
}

// destinationEnv is what replan and links work with: the destination alone.
// With change unset its host can only be read.
func (m *mcpServer) destinationEnv(ctx context.Context, j *job, change bool) (*steps.Env, func(), error) {
	bad := func(err error) error {
		return &coded{code: codeConfig, say: "the config lacks something this needs", err: err}
	}
	rules, err := plan.RulesFrom(m.cfg.Layout)
	switch {
	case err != nil:
		return nil, nil, bad(err)
	case rules.DestRoot == "":
		return nil, nil, bad(errors.New("layout.dest_root is not set"))
	case m.cfg.Destination.SSH.Host == "":
		return nil, nil, bad(errors.New("destination.ssh.host is not set"))
	}
	env := &steps.Env{Rules: rules, Log: &jobLog{j: j}}
	if env.DstPaths, err = pathmap.New(m.cfg.Destination.Paths); err != nil {
		return nil, nil, bad(err)
	}
	if env.Durations, err = m.durations(ctx, j); err != nil {
		return nil, nil, err
	}
	j.step("connecting", 0, 0)
	if env.Dst, err = m.openServer(ctx, "destination", mcpDial); err != nil {
		return nil, nil, err
	}
	if !change {
		fs, err := m.onlyLook(ctx, j, "destination", m.cfg.Destination.SSH)
		env.DstFS = fs
		return env, func() {}, err
	}
	fs, err := m.changing(ctx, "destination", m.cfg.Destination.SSH)
	env.DstFS = fs
	return env, func() { _ = fs.Close() }, err
}

// openJournal takes the run lock without waiting for it.
func (m *mcpServer) openJournal(ctx context.Context, j *job, env *steps.Env, tool string) error {
	if err := openRun(ctx, m.cfg, env, "mcp "+tool, nil); err != nil {
		return err
	}
	j.journal = env.Journal
	return nil
}

// quietly holds the run lock for a change of a server that needs no
// journal, and refuses while a run is unfinished.
func (m *mcpServer) quietly(f func() error) error {
	lock, err := journal.Lock(m.cfg.Journal)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if left, err := journal.Unfinished(m.cfg.Journal); err != nil || len(left) > 0 {
		return errors.Join(err, journal.ErrUnfinished)
	}
	return f()
}

// jobLog makes the steps' progress lines a job's progress, and keeps the
// others as messages.
type jobLog struct {
	j    *job
	mu   sync.Mutex
	rest string
}

var countLine = regexp.MustCompile(`^([a-z][a-z' :-]*): (\d+)/(\d+)$`)

func (l *jobLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	lines := strings.Split(l.rest+string(p), "\n")
	l.rest = lines[len(lines)-1]
	for _, line := range lines[:len(lines)-1] {
		if c := countLine.FindStringSubmatch(line); c != nil {
			done, _ := strconv.Atoi(c[2])
			total, _ := strconv.Atoi(c[3])
			l.j.step(c[1], done, total)
			continue
		}
		// These two announce a step the server then takes its time for.
		if step, _, _ := strings.Cut(line, ": "); step == "identify" || step == "generate" {
			l.j.step(step, 0, 0)
		}
		l.j.say(line)
	}
	return len(p), nil
}

var _ io.Writer = (*jobLog)(nil)

// record writes what a change is about to overwrite or delete on a server,
// which has no undo. It is on disk before anything is changed; when it
// cannot be written, nothing is.
func (m *mcpServer) record(tool string, before any) (string, error) {
	fail := func(err error) (string, error) {
		return "", &coded{code: codeFailed, say: "the record of what was there cannot be written, so nothing was changed", err: err}
	}
	b, err := json.MarshalIndent(map[string]any{"tool": tool, "written": time.Now().UTC(), "before": before}, "", "  ")
	if err != nil {
		return fail(err)
	}
	if err := os.MkdirAll(m.cfg.Reports, 0o700); err != nil {
		return fail(err)
	}
	p := filepath.Join(m.cfg.Reports, "before-"+strings.TrimPrefix(tool, "apply_")+"-"+time.Now().UTC().Format("20060102T150405.000000000Z")+".json")
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fail(err)
	}
	_, err = f.Write(append(b, '\n'))
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return fail(err)
	}
	return p, nil
}

// aName stands in a command for a name the AI gave without --show-names, or
// one no shell takes the same way everywhere.
const aName = "NAME"

// plainWord needs no quotes in any shell: % , and @ mean something on
// Windows, and a leading = in zsh.
var plainWord = regexp.MustCompile(`^[\pL\pN_./][\pL\pN_+=:./-]*$`)

// shellWord quotes s for the shells of this system, or gives "" when there
// is no safe way.
func shellWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	if s == "" || visible(s) != s {
		return ""
	}
	if runtime.GOOS == "windows" {
		// cmd and PowerShell agree on double quotes only without these.
		if strings.ContainsAny(s, "\"$`%!^") || strings.HasSuffix(s, `\`) {
			return ""
		}
		return `"` + s + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// command is an apograph command line for the person, on the config this
// server uses. args are quoted already.
func (m *mcpServer) command(args ...string) string {
	out := []string{"apograph"}
	if m.configPath != "" {
		p := "FILE"
		if w := shellWord(m.configPath); m.showNames && w != "" && m.scrub.value(w) == w {
			p = w
		}
		out = append(out, "--config", p)
	}
	return strings.Join(append(out, args...), " ")
}

// selecting is the flags that select what a call did.
func (m *mcpServer) selecting(e list.Entry, id string) []string {
	if n, _, ok := strings.Cut(id, "-"); ok {
		return []string{"--entry", n}
	}
	w := aName
	if q := shellWord(e.Name()); m.showNames && q != "" && m.scrub.value(q) == q {
		w = q
	}
	return []string{"--" + e.Kind(), w}
}
