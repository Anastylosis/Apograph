package files

import (
	"context"
	"errors"
)

// ActOp is what an Act does.
type ActOp string

const (
	// ActMove links To to From, then removes From.
	ActMove ActOp = "move"
	ActLink ActOp = "link"
	// ActWrite creates To with Data.
	ActWrite ActOp = "write"
	// ActRemove deletes the file From.
	ActRemove ActOp = "remove"
	// ActPrune removes the folder From if it is empty.
	ActPrune ActOp = "prune"
)

// Act is one change to a host's files. Like the FS calls, it never
// replaces what is at To; the folders of To are made as needed.
type Act struct {
	Op   ActOp
	From string
	To   string
	Data []byte
}

// Grouper is an FS that carries out many acts in one round trip.
type Grouper interface {
	// Group carries acts out in order, whatever became of the ones before,
	// and gives each one's error. As with Move, ErrNotDone marks one that
	// changed nothing, and ErrHalfDone a move between its link and its
	// unlink, or an act nobody knows the outcome of.
	Group(ctx context.Context, acts []Act) []error
}

// Group carries out acts on fs: together where the host can, else one by
// one. It checks no names but To itself; Listings.Taken finds those that
// differ in case.
func Group(ctx context.Context, fs FS, acts []Act) []error {
	if len(acts) == 0 {
		return nil
	}
	if g, ok := fs.(Grouper); ok {
		return g.Group(ctx, acts)
	}
	errs := make([]error, len(acts))
	for i, a := range acts {
		if err := ctx.Err(); err != nil {
			errs[i] = errors.Join(ErrNotDone, err)
			continue
		}
		errs[i] = act(ctx, fs, a)
	}
	return errs
}

func act(ctx context.Context, fs FS, a Act) error {
	switch a.Op {
	case ActRemove, ActPrune:
		if err := fs.Remove(ctx, a.From); err != nil {
			return errors.Join(ErrNotDone, err)
		}
		return nil
	case ActWrite:
		err := mkdirFor(ctx, fs, a.To)
		if err == nil {
			err = fs.WriteFile(ctx, a.To, a.Data)
			if errors.Is(err, ErrExist) {
				err = errors.Join(ErrNotDone, err)
			}
		}
		return err
	}
	if err := mkdirFor(ctx, fs, a.To); err != nil {
		return err
	}
	if err := fs.Link(ctx, a.From, a.To); err != nil {
		return errors.Join(ErrNotDone, err)
	}
	if a.Op == ActLink {
		return nil
	}
	return unlink(ctx, fs, a.From, a.To)
}
