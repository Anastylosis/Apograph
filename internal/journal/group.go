package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"time"

	"github.com/Anastylosis/Apograph/internal/files"
)

// Group journals acts and has the host carry them out together: the intents
// of all are written and synced at once, and what became of them after. It
// gives each act's error. Removals are not journaled, as ever. Names are
// checked against dirs, which follows the changes.
func (j *Journal) Group(ctx context.Context, side string, fs files.FS, dirs *files.Listings, acts []files.Act) []error {
	errs := make([]error, len(acts))
	var todo []files.Act
	var at []int
	var entries []Entry
	var seqOf []int // index into entries, -1 for a removal
	for i, a := range acts {
		if a.Op == files.ActRemove || a.Op == files.ActPrune {
			dirs.Drop(a.From)
			todo, at, seqOf = append(todo, a), append(at, i), append(seqOf, -1)
			continue
		}
		if a.From == a.To {
			continue
		}
		// As in Move: a taken name is refused before anything is journaled.
		if errs[i] = dirs.Taken(ctx, a.To, ""); errs[i] != nil {
			continue
		}
		var created []string
		if created, errs[i] = dirs.MissingDirs(ctx, path.Dir(a.To)); errs[i] != nil {
			continue
		}
		dirs.Add(a.To)
		todo, at, seqOf = append(todo, a), append(at, i), append(seqOf, len(entries))
		entries = append(entries, Entry{Op: Op(a.Op), Side: side, From: a.From, To: a.To, Created: created})
	}
	if len(todo) == 0 {
		return errs
	}
	if err := j.begin(entries); err != nil {
		for k, i := range at {
			errs[i] = errors.Join(files.ErrNotDone, err)
			if todo[k].To != "" {
				dirs.Drop(todo[k].To)
			}
		}
		return errs
	}
	var outcomes []Entry
	for k, err := range files.Group(ctx, fs, todo) {
		a, i := todo[k], at[k]
		errs[i] = err
		if err == nil && a.Op == files.ActMove {
			dirs.Drop(a.From)
		}
		if err != nil && a.To != "" {
			dirs.Drop(a.To)
		}
		if seqOf[k] < 0 {
			continue
		}
		o := Entry{Seq: entries[seqOf[k]].Seq, Done: err == nil, Failed: errors.Is(err, files.ErrNotDone), Time: time.Now().UTC()}
		if o.Done || o.Failed {
			outcomes = append(outcomes, o)
		}
	}
	if err := j.writeAll(outcomes); err != nil {
		// The acts stand, and undo finds that out from the disk.
		errs[at[len(at)-1]] = errors.Join(errs[at[len(at)-1]], err)
		return errs
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, o := range outcomes {
		if o.Failed {
			j.failed++
		}
	}
	return errs
}

// begin numbers entries and writes them as intents.
func (j *Journal) begin(entries []Entry) error {
	j.mu.Lock()
	now := time.Now().UTC()
	for i := range entries {
		j.seq++
		entries[i].Seq, entries[i].Time = j.seq, now
	}
	j.mu.Unlock()
	return j.writeAll(entries)
}

// writeAll writes entries, one a line, with one sync.
func (j *Journal) writeAll(entries []Entry) error {
	if len(entries) == 0 {
		return nil
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, e := range entries {
		if err := enc.Encode(e); err != nil {
			return fmt.Errorf("journal: %w", err)
		}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.append(b.Bytes())
}
