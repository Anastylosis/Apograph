// Package journal records a run's file operations as they happen, so an
// interrupted run can be reversed. Each operation is written as an intent
// before it is done and marked done after; both lines are synced to disk.
// A run that finishes deletes its journal. One that does not leaves it
// behind, and no new run starts until it is undone.
package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/shared/runlock"
)

type Op string

const (
	OpMove  Op = "move"
	OpLink  Op = "link"
	OpWrite Op = "write"
	// OpCopy is a file copied in from elsewhere; undo deletes the copy.
	OpCopy Op = "copy"
)

// Entry is one operation on one side's host. Paths are host paths.
type Entry struct {
	Seq  int    `json:"seq"`
	Op   Op     `json:"op,omitempty"`
	Side string `json:"side,omitempty"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// Created is the folders the operation made, innermost first.
	Created []string `json:"created,omitempty"`
	Done    bool     `json:"done,omitempty"`
	// Failed marks an operation that failed leaving everything as it was;
	// undo skips it.
	Failed bool      `json:"failed,omitempty"`
	Time   time.Time `json:"time"`
}

// Header is a journal's first line.
type Header struct {
	Run     string    `json:"run"`
	Command string    `json:"command"`
	Started time.Time `json:"started"`
}

var (
	ErrLocked = errors.New("journal: another apograph run is in progress")
	// ErrUnfinished means an earlier run was interrupted; undo it first.
	ErrUnfinished = errors.New("journal: an earlier run did not finish")
)

// Journal is the open journal of the current run, which also holds the run
// lock.
type Journal struct {
	mu       sync.Mutex
	path     string
	f        *os.File
	seq      int
	failed   int   // operations that left everything as it was, or stand for good
	header   int64 // the length of the first line
	lock     *runlock.Lock
	onFinish []func()
}

// OnFinish has Finish call f once the journal is gone: for what must last
// exactly as long as the run may still need undoing.
func (j *Journal) OnFinish(f func()) { j.onFinish = append(j.onFinish, f) }

// Open takes the run lock in dir and starts a journal for command. It fails
// with ErrLocked while another run holds the lock, and with ErrUnfinished,
// naming the file, when an earlier journal is there.
func Open(dir, command string) (*Journal, error) {
	lock, err := Lock(dir)
	if err != nil {
		return nil, err
	}
	return start(lock, dir, command)
}

// OpenWait is Open, but waits for another run to release the lock, calling
// waiting once if it has to.
func OpenWait(ctx context.Context, dir, command string, waiting func()) (*Journal, error) {
	lock, err := Wait(ctx, dir, waiting)
	if err != nil {
		return nil, err
	}
	return start(lock, dir, command)
}

func start(lock *runlock.Lock, dir, command string) (*Journal, error) {
	fail := func(err error) (*Journal, error) {
		_ = lock.Close()
		return nil, err
	}
	left, err := Unfinished(dir)
	if err != nil {
		return fail(err)
	}
	if len(left) > 0 {
		return fail(fmt.Errorf("%w: %s (apograph undo reverses it)", ErrUnfinished, left[0]))
	}
	now := time.Now().UTC()
	run := now.Format("20060102T150405.000000000Z")
	p := filepath.Join(dir, "run-"+run+".jsonl")
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fail(err)
	}
	j := &Journal{path: p, f: f, lock: lock}
	if err := j.write(Header{Run: run, Command: command, Started: now}); err != nil {
		_ = f.Close()
		_ = os.Remove(p)
		return fail(err)
	}
	if j.header, err = f.Seek(0, io.SeekCurrent); err != nil {
		_ = f.Close()
		_ = os.Remove(p)
		return fail(err)
	}
	return j, nil
}

// Lock takes the run lock in dir without starting a journal (undo).
func Lock(dir string) (*runlock.Lock, error) {
	return locked(dir, runlock.Try)
}

// Wait is Lock, but waits while another run holds the lock.
func Wait(ctx context.Context, dir string, waiting func()) (*runlock.Lock, error) {
	return locked(dir, func(p string) (*runlock.Lock, error) {
		return runlock.Wait(ctx, p, runlock.Options{Poll: pollLock, Notice: waiting})
	})
}

func locked(dir string, take func(string) (*runlock.Lock, error)) (*runlock.Lock, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	l, err := take(filepath.Join(dir, "lock"))
	if errors.Is(err, runlock.ErrLocked) {
		return nil, ErrLocked
	}
	return l, err
}

var pollLock = 2 * time.Second

// Unfinished lists the journals left in dir, oldest first.
func Unfinished(dir string) ([]string, error) {
	m, err := filepath.Glob(filepath.Join(dir, "run-*.jsonl"))
	sort.Strings(m)
	return m, err
}

func (j *Journal) Path() string { return j.path }

// Empty says that there is nothing to undo: no operation was recorded, or
// none that did anything.
func (j *Journal) Empty() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.seq == j.failed
}

func (j *Journal) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return j.append(append(b, '\n'))
}

func (j *Journal) append(b []byte) error {
	if _, err := j.f.Write(b); err != nil {
		return fmt.Errorf("journal: %w", err)
	}
	if err := j.f.Sync(); err != nil {
		return fmt.Errorf("journal: %w", err)
	}
	return nil
}

// Do records e, runs act, and marks e done if act succeeds. A failed act
// leaves the intent recorded: undo finds out from the files how far it got.
func (j *Journal) Do(e Entry, act func() error) error {
	seq, err := j.Begin(e)
	if err != nil {
		return err
	}
	if err := act(); err != nil {
		if errors.Is(err, files.ErrNotDone) {
			if ferr := j.fail(seq); ferr != nil {
				return errors.Join(err, ferr)
			}
		}
		return err
	}
	return j.Done(seq)
}

// Begin records the intent of e and returns its number for Done: for
// operations carried out in batches, such as a copy of many files.
func (j *Journal) Begin(e Entry) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.seq++
	e.Seq, e.Done, e.Time = j.seq, false, time.Now().UTC()
	return e.Seq, j.write(e)
}

// Done marks an operation from Begin as carried out.
func (j *Journal) Done(seq int) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.write(Entry{Seq: seq, Done: true, Time: time.Now().UTC()})
}

func (j *Journal) fail(seq int) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	err := j.write(Entry{Seq: seq, Failed: true, Time: time.Now().UTC()})
	if err == nil {
		j.failed++
	}
	return err
}

// Finish ends a run that completed: the journal is deleted and the lock
// released.
func (j *Journal) Finish() error {
	err := j.f.Close()
	if err == nil {
		err = os.Remove(j.path)
	}
	if err == nil {
		for _, f := range j.onFinish {
			f()
		}
	}
	_ = j.lock.Close()
	return err
}

// Settle lets everything recorded so far stand: an undo from here on
// reverses only what follows. The run keeps its lock and its journal file.
func (j *Journal) Settle() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.f.Truncate(j.header); err != nil {
		return fmt.Errorf("journal: %w", err)
	}
	if _, err := j.f.Seek(j.header, io.SeekStart); err != nil {
		return fmt.Errorf("journal: %w", err)
	}
	if err := j.f.Sync(); err != nil {
		return fmt.Errorf("journal: %w", err)
	}
	j.failed = j.seq
	return nil
}

// Abandon ends a run that failed: the journal stays for undo.
func (j *Journal) Abandon() {
	_ = j.f.Close()
	_ = j.lock.Close()
}

// Read parses a journal. A torn last line, from a crash mid-write, is
// dropped: its operation had not started.
func Read(p string) (Header, []Entry, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return Header{}, nil, err
	}
	lines := bytes.Split(data, []byte("\n"))
	// After the last newline is either nothing or a torn line.
	lines = lines[:len(lines)-1]
	var h Header
	if len(lines) == 0 {
		return h, nil, fmt.Errorf("journal %s: empty", p)
	}
	if err := json.Unmarshal(lines[0], &h); err != nil {
		return h, nil, fmt.Errorf("journal %s: header: %w", p, err)
	}
	var entries []Entry
	bySeq := map[int]int{}
	for n, line := range lines[1:] {
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			return h, nil, fmt.Errorf("journal %s: line %d: %w", p, n+2, err)
		}
		if e.Op == "" {
			if i, ok := bySeq[e.Seq]; ok {
				entries[i].Done = entries[i].Done || e.Done
				entries[i].Failed = entries[i].Failed || e.Failed
			}
			continue
		}
		bySeq[e.Seq] = len(entries)
		entries = append(entries, e)
	}
	return h, entries, nil
}

func removeJournal(p string) error { return os.Remove(p) }
