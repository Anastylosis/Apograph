package journal

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/Anastylosis/Apograph/internal/files"
)

// Step is one reversal, as Undo reports it.
type Step struct {
	Entry  Entry
	Action string
	Err    error
}

// Undo reverses the journal at p, newest operation first, on the hosts in
// sides, and stops at the first step that fails. An operation whose intent was written but not its completion is
// judged by what is on disk. With dryRun nothing changes. The journal is
// deleted only when every step succeeded and dryRun is false.
func Undo(ctx context.Context, p string, sides map[string]files.FS, dryRun bool) ([]Step, error) {
	_, entries, err := Read(p)
	if err != nil {
		return nil, err
	}
	if dryRun {
		seen := map[string]files.FS{}
		for side, fs := range sides {
			seen[side] = newShadow(fs)
		}
		sides = seen
	}
	var steps []Step
	var errs []error
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		fs, ok := sides[e.Side]
		if !ok {
			err := fmt.Errorf("no connection to the %s host", e.Side)
			steps = append(steps, Step{Entry: e, Err: err})
			errs = append(errs, err)
			break
		}
		var action string
		var err error
		if e.Failed {
			action = "nothing to do: failed without changing anything"
		} else {
			action, err = reverse(ctx, fs, e, dryRun)
			if dryRun && err == nil {
				// On the shadow, so the next step finds what this one leaves,
				// and a step that is going to fail says so now.
				_, err = reverse(ctx, fs, e, false)
			}
		}
		steps = append(steps, Step{Entry: e, Action: action, Err: err})
		if err != nil {
			// Older operations may rest on this one: a copy removed after its
			// source failed to come back out of quarantine would be the last.
			// Stop; a later undo picks up here, judging each step by the disk.
			errs = append(errs, fmt.Errorf("%s %s: %w; stopped there, undo again once that is fixed", e.Op, e.To, err))
			break
		}
		if !dryRun {
			for _, d := range e.Created {
				// Fails, and is meant to, when something else is in the folder now.
				_ = fs.Remove(ctx, d)
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return steps, err
	}
	if dryRun {
		return steps, nil
	}
	return steps, removeJournal(p)
}

func exists(ctx context.Context, fs files.FS, p string) (files.Info, bool, error) {
	info, err := fs.Stat(ctx, p)
	if errors.Is(err, files.ErrNotExist) {
		return info, false, nil
	}
	return info, err == nil, err
}

// listed is exists for a name spelled exactly so.
func listed(ctx context.Context, fs files.FS, p string) (files.Info, bool, error) {
	entries, err := fs.ReadDir(ctx, path.Dir(p))
	if err != nil && !errors.Is(err, files.ErrNotExist) {
		return files.Info{}, false, err
	}
	for _, info := range entries {
		if info.Name == path.Base(p) {
			return info, true, nil
		}
	}
	return files.Info{}, false, nil
}

func reverse(ctx context.Context, fs files.FS, e Entry, dryRun bool) (string, error) {
	switch e.Op {
	case OpMove:
		return reverseMove(ctx, fs, e, dryRun)
	case OpLink, OpWrite, OpCopy:
		_, there, err := exists(ctx, fs, e.To)
		if err != nil {
			return "", err
		}
		if !there {
			return "nothing to do: never created", nil
		}
		if dryRun {
			return "would remove " + e.To, nil
		}
		return "removed " + e.To, fs.Remove(ctx, e.To)
	}
	return "", fmt.Errorf("unknown operation %q", e.Op)
}

func reverseMove(ctx context.Context, fs files.FS, e Entry, dryRun bool) (string, error) {
	if e.From == e.To {
		return "nothing to do: never moved", nil
	}
	exists := exists
	if strings.EqualFold(e.From, e.To) {
		// Where case is ignored, both names answer for the one file.
		exists = listed
	}
	src, atFrom, err := exists(ctx, fs, e.From)
	if err != nil {
		return "", err
	}
	dst, atTo, err := exists(ctx, fs, e.To)
	if err != nil {
		return "", err
	}
	_, atTmp, err := exists(ctx, fs, files.CaseTemp(e.To))
	if err != nil {
		return "", err
	}
	switch {
	case atFrom && atTo:
		// Linked but not yet unlinked: the two names are one file. The
		// target was free when the move was journaled, so it is ours; a
		// different size or time says otherwise.
		if src.Size != dst.Size || !src.ModTime.Equal(dst.ModTime) {
			return "", fmt.Errorf("both %s and %s exist and differ; left alone", e.From, e.To)
		}
		if dryRun {
			return "would remove the second link " + e.To, nil
		}
		return "removed the second link " + e.To, fs.Remove(ctx, e.To)
	case atFrom:
		if atTmp {
			// A change of case stopped after its first link.
			if dryRun {
				return "would remove " + files.CaseTemp(e.To), nil
			}
			return "removed " + files.CaseTemp(e.To), fs.Remove(ctx, files.CaseTemp(e.To))
		}
		return "nothing to do: never moved", nil
	case atTo:
		if dryRun {
			return "would move " + e.To + " back to " + e.From, nil
		}
		if atTmp {
			// First: moving back needs the same temporary name.
			if err := fs.Remove(ctx, files.CaseTemp(e.To)); err != nil {
				return "", err
			}
		}
		if err := files.Move(ctx, fs, e.To, e.From); err != nil {
			return "", err
		}
		return "moved back to " + e.From, nil
	case atTmp:
		if dryRun {
			return "would move " + files.CaseTemp(e.To) + " back to " + e.From, nil
		}
		return "moved back to " + e.From, files.Move(ctx, fs, files.CaseTemp(e.To), e.From)
	}
	return "", fmt.Errorf("neither %s nor %s exists", e.From, e.To)
}
