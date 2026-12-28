package steps

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"
)

// lookers is how many files are looked at at once: over a network the
// round trips are the cost, not the disks.
const lookers = 8

// each runs f for 0 to n-1, up to workers at a time, and stops at the first
// error, which it returns.
func each(ctx context.Context, workers, n int, f func(i int) error) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(workers, n) {
		wg.Go(func() {
			for i := range next {
				if err := f(i); err != nil {
					stop(err)
				}
			}
		})
	}
	for i := range n {
		if ctx.Err() != nil {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()
	return context.Cause(ctx)
}

// quiet is how long a step may take before it says how far it is, and how
// often it then does.
var quiet = 5 * time.Second

// progress counts what up to total, and logs how far it is when that takes
// long. The function it returns counts one.
func (env *Env) progress(what string, total int) func() { return Progress(env.Log, what, total) }

// Progress is a counter of what up to total that writes to w, when not
// nil, how far it is once that takes long.
func Progress(w io.Writer, what string, total int) func() {
	var mu sync.Mutex
	n, last := 0, time.Now()
	return func() {
		mu.Lock()
		defer mu.Unlock()
		n++
		if w == nil || time.Since(last) < quiet {
			return
		}
		last = time.Now()
		logLine(w, "%s: %d/%d", what, n, total)
	}
}

// logMu keeps lines whole: several files are looked at at once.
var logMu sync.Mutex

func logLine(w io.Writer, format string, args ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	fmt.Fprintf(w, format+"\n", args...)
}
