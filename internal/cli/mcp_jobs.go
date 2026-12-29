package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// job is one plan, one preview or one look at the quarantine. It outlives the call that
// started it, since it may take longer than AI apps wait for an answer.
type job struct {
	id, kind string
	started  time.Time
	cancel   context.CancelFunc
	ended    chan struct{} // closed when the work has really stopped

	mu          sync.Mutex
	end         time.Time
	stopped     bool
	err         error
	doing       string
	done, total int
	plan        *planResult
	preview     *previewResult
	quarantine  *quarantineResult
}

func (j *job) running() bool {
	select {
	case <-j.ended:
		return false
	default:
		return true
	}
}

// step says what the job is at. Counts of one step only grow, though
// goroutines may report out of order.
func (j *job) step(doing string, done, total int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if doing == j.doing {
		done = max(done, j.done)
	}
	j.doing, j.done, j.total = doing, done, total
}

// begin is step for one that may have the name of the last but starts over.
func (j *job) begin(doing string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.doing, j.done, j.total = doing, 0, 0
}

// count is step for work whose size nobody knows.
func (j *job) count(doing string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if doing != j.doing {
		j.doing, j.done, j.total = doing, 0, 0
	}
	j.done++
}

// start runs work as a job and waits a little for it. A call that is
// cancelled while it waits takes its job with it.
func (m *mcpServer) start(ctx context.Context, req *mcp.CallToolRequest, kind string, work func(context.Context, *job) error) (mcpJob, error) {
	m.mu.Lock()
	if n := len(m.jobs); n > 0 && m.jobs[n-1].running() {
		j := m.jobs[n-1]
		m.mu.Unlock()
		return mcpJob{}, &mcpError{Code: codeBusy, Message: fmt.Sprintf("job %s (%s) is still running; look with %s, or end it with %s", j.id, j.kind, toolStatus, toolStop)}
	}
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		return mcpJob{}, context.Canceled
	}
	m.last++
	jctx, cancel := context.WithCancel(m.ctx)
	j := &job{id: strconv.Itoa(m.last), kind: kind, started: time.Now(), cancel: cancel, ended: make(chan struct{}), doing: "starting"}
	m.jobs = append(m.jobs, j)
	m.jobs = slices.Clone(m.jobs[max(0, len(m.jobs)-mcpJobs):])
	m.mu.Unlock()

	go func() {
		defer close(j.ended)
		defer cancel()
		err := m.guarded(func() error { return work(jctx, j) })
		j.mu.Lock()
		defer j.mu.Unlock()
		j.end, j.err = time.Now(), err
		j.stopped = err != nil && jctx.Err() != nil
	}()

	m.follow(ctx, req, j, m.wait)
	if ctx.Err() != nil {
		j.cancel()
		return mcpJob{}, ctx.Err()
	}
	if !j.running() {
		j.mu.Lock()
		err, stopped := j.err, j.stopped
		j.mu.Unlock()
		if err != nil && !stopped {
			return mcpJob{}, err
		}
	}
	return m.view(j, 0), nil
}

// guarded makes a panic an error, on whatever goroutine it runs.
func (m *mcpServer) guarded(f func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = m.panicked(p)
		}
	}()
	return f()
}

// within is f's answer, or an error once limit is over, though f may never
// come back: a dead disk or a hung ssh-agent knows no context. An answer
// that comes too late goes to drop.
func within[T any](ctx context.Context, m *mcpServer, limit time.Duration, f func(context.Context) (T, error), drop func(T)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	type answer struct {
		v   T
		err error
	}
	got := make(chan answer, 1)
	go func() {
		var a answer
		a.err = m.guarded(func() (err error) { a.v, err = f(ctx); return err })
		got <- a
	}()
	select {
	case a := <-got:
		cancel()
		return a.v, a.err
	case <-ctx.Done():
	}
	// f may be giving up just now, with a better reason.
	select {
	case a := <-got:
		cancel()
		return a.v, a.err
	case <-time.After(time.Second):
	}
	go func() {
		a := <-got
		cancel()
		if a.err == nil && drop != nil {
			_ = m.guarded(func() error { drop(a.v); return nil })
		}
	}()
	var none T
	return none, ctx.Err()
}

// alone is within for one f of a kind at a time, so that those which never
// come back do not pile up: the next waits, and gives up in time.
func alone[T any](ctx context.Context, m *mcpServer, kind string, limit time.Duration, f func(context.Context) (T, error), drop func(T)) (T, error) {
	gate, _ := m.gates.LoadOrStore(kind, make(chan struct{}, 1))
	one := gate.(chan struct{})
	return within(ctx, m, limit, func(ctx context.Context) (T, error) {
		select {
		case one <- struct{}{}:
		case <-ctx.Done():
			var none T
			return none, ctx.Err()
		}
		defer func() { <-one }()
		return f(ctx)
	}, drop)
}

// follow waits for a job, telling the app how it goes if the app wants that.
func (m *mcpServer) follow(ctx context.Context, req *mcp.CallToolRequest, j *job, wait time.Duration) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	tick := time.NewTicker(mcpTick)
	defer tick.Stop()
	token := req.Params.GetProgressToken()
	last := 0.0
	for {
		select {
		case <-j.ended:
			return
		case <-timer.C:
			return
		case <-ctx.Done():
			return
		case <-tick.C:
			if token == nil {
				continue
			}
			j.mu.Lock()
			p := &mcp.ProgressNotificationParams{ProgressToken: token, Message: j.line()}
			j.mu.Unlock()
			// The protocol wants a number that grows with each message, and
			// the counts start over at each step.
			last++
			p.Progress = last
			nctx, cancel := context.WithTimeout(ctx, time.Second)
			if req.Session.NotifyProgress(nctx, p) != nil {
				token = nil
			}
			cancel()
		}
	}
}

// mcpTick is how often a waiting call reports progress.
var mcpTick = 2 * time.Second

// line is where the job is, in words. The caller holds j.mu.
func (j *job) line() string {
	switch {
	case j.total > 0:
		return fmt.Sprintf("%s: %d of %d", j.doing, j.done, j.total)
	case j.done > 0:
		return fmt.Sprintf("%s: %d", j.doing, j.done)
	}
	return j.doing
}

// end stops a job and gives it a moment to notice.
func (m *mcpServer) end(ctx context.Context, j *job, most time.Duration) {
	j.cancel()
	select {
	case <-j.ended:
	case <-ctx.Done():
	case <-time.After(most):
	}
}

// close stops everything. Jobs only read, so nothing waits long for them.
func (m *mcpServer) close() {
	m.stop()
	m.mu.Lock()
	jobs := slices.Clone(m.jobs)
	m.mu.Unlock()
	for _, j := range jobs {
		if j.running() {
			m.end(context.Background(), j, mcpGrace)
		}
	}
}

func (m *mcpServer) find(id string) (*job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range slices.Backward(m.jobs) {
		if id == "" || j.id == id {
			return j, nil
		}
	}
	if id == "" {
		return nil, &mcpError{Code: codeNotFound, Message: "no job has been started since the server started"}
	}
	return nil, &mcpError{Code: codeNotFound, Message: "no job has that id; the oldest are forgotten, and all of them when the app restarts"}
}

type mcpJob struct {
	Job     string `json:"job"`
	Kind    string `json:"kind"`
	State   string `json:"state" jsonschema:"running, stopping, stopped, failed or finished"`
	Seconds int    `json:"seconds" jsonschema:"how long it ran, or has run"`
	Doing   string `json:"doing,omitempty" jsonschema:"what a running job is at"`

	Error      *mcpError      `json:"error,omitempty"`
	Plan       *mcpPlan       `json:"plan,omitempty"`
	Preview    *mcpPreview    `json:"preview,omitempty"`
	Quarantine *mcpQuarantine `json:"quarantine,omitempty"`
	NextOffset int            `json:"next_offset,omitempty" jsonschema:"where the next part of the files or days starts; give it to job_status"`
	Note       string         `json:"note,omitempty"`
}

func (m *mcpServer) view(j *job, offset int) mcpJob {
	running := j.running()
	j.mu.Lock()
	defer j.mu.Unlock()
	out := mcpJob{Job: j.id, Kind: j.kind, State: "finished"}
	end := j.end
	switch {
	case running:
		out.State, out.Doing, end = "running", j.line(), time.Now()
	case j.stopped:
		out.State = "stopped"
	case j.err != nil:
		out.State, out.Error = "failed", m.explain(j.err)
	}
	out.Seconds = int(end.Sub(j.started).Seconds())
	if running {
		return out
	}
	room := mcpAnswer
	switch {
	case j.plan != nil:
		out.Plan, out.NextOffset = j.plan.part(offset, &room)
		if j.plan.head.Library == "source" {
			out.Note = "this counts every file the source has, those already on the destination included; " + m.asksPreview() + " says what would really come over"
		}
	case j.preview != nil:
		out.Preview, out.NextOffset = j.preview.part(offset, &room)
	case j.quarantine != nil:
		out.Quarantine, out.NextOffset = j.quarantine.part(offset, &room)
	}
	return out
}

// asksPreview is what tells what a run would do, with preview_run or without.
func (m *mcpServer) asksPreview() string {
	if slices.Contains(m.disable, toolPreview) {
		return "a dry run of `apograph run` in a terminal"
	}
	return toolPreview
}

// part is up to mcpRows items from offset that fit in room bytes, and where
// the next part starts, or 0.
func part[T any](items []T, offset int, room *int) ([]T, int) {
	if offset >= len(items) {
		return []T{}, 0
	}
	n := 0
	for _, it := range items[offset:] {
		b, _ := json.Marshal(it)
		if *room -= len(b); n == mcpRows || *room < 0 && n > 0 {
			return slices.Clone(items[offset : offset+n]), offset + n
		}
		n++
	}
	return slices.Clone(items[offset:]), 0
}

type statusArgs struct {
	Job    string `json:"job,omitempty" jsonschema:"the job's id; the latest one when left out"`
	Wait   int    `json:"wait_seconds,omitempty" jsonschema:"how long to wait for a running job to end, at most 50"`
	Offset int    `json:"offset,omitempty" jsonschema:"next_offset of the part before"`
}

func (m *mcpServer) status(ctx context.Context, req *mcp.CallToolRequest, in statusArgs) (mcpJob, error) {
	if in.Offset < 0 || in.Wait < 0 {
		return mcpJob{}, mcpInvalid("offset and wait_seconds cannot be negative")
	}
	j, err := m.find(in.Job)
	if err != nil {
		return mcpJob{}, err
	}
	if in.Wait > 0 {
		m.follow(ctx, req, j, min(time.Duration(min(in.Wait, 1000))*time.Second, mcpMostWait))
		if ctx.Err() != nil {
			return mcpJob{}, ctx.Err()
		}
	}
	return m.view(j, in.Offset), nil
}

type stopArgs struct {
	Job string `json:"job,omitempty" jsonschema:"the job's id; the latest one when left out"`
}

func (m *mcpServer) stopJob(ctx context.Context, _ *mcp.CallToolRequest, in stopArgs) (mcpJob, error) {
	j, err := m.find(in.Job)
	if err != nil {
		return mcpJob{}, err
	}
	m.end(ctx, j, mcpStopWait)
	out := m.view(j, 0)
	if out.State == "running" {
		out.State = "stopping"
		out.Note = "it has not stopped yet, as something it reads does not answer. If it stays so, restarting the app ends it"
	}
	return out, nil
}
