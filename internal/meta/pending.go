package meta

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/Anastylosis/Apograph/internal/server"
)

// PendingName is the file in the journal folder that remembers arrivals whose
// metadata has not been brought over: a run was cut, or a server refused it.
const PendingName = "metadata-pending.json"

// Pending is one such arrival, between the two servers it was between.
type Pending struct {
	From    string `json:"source_server"`
	To      string `json:"destination_server"`
	Oshash  string `json:"oshash"`
	SceneID string `json:"source_scene"`
	Path    string `json:"path,omitempty"`
}

// PendingFile keeps the arrivals waiting between From and To. Those of other
// servers in the same file are left as they are.
type PendingFile struct{ Path, From, To string }

func (f PendingFile) read() (mine, others []Pending, err error) {
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var all []Pending
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", f.Path, err)
	}
	for _, p := range all {
		if p.From == f.From && p.To == f.To {
			mine = append(mine, p)
		} else {
			others = append(others, p)
		}
	}
	return mine, others, nil
}

// Read lists the arrivals waiting.
func (f PendingFile) Read() ([]Pending, error) {
	mine, _, err := f.read()
	return mine, err
}

// Write replaces the arrivals waiting, removing the file when none are left.
func (f PendingFile) Write(as []Arrival) error {
	if f.Path == "" {
		return nil
	}
	_, all, err := f.read()
	if err != nil {
		return err
	}
	for _, a := range as {
		all = append(all, Pending{f.From, f.To, a.Oshash, a.Source.ID, firstPath(a.Source)})
	}
	if len(all) == 0 {
		if err := os.Remove(f.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
		return err
	}
	tmp := f.Path + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.Path)
}

// Arrivals reads the source scenes of those waiting, leaving out the ones
// already among have. A scene the source no longer has is dropped: there is
// nothing left to bring.
func (env *Env) Arrivals(ctx context.Context, waiting []Pending, have []Arrival) ([]Arrival, error) {
	out := have
	for _, p := range waiting {
		if slices.ContainsFunc(out, func(a Arrival) bool { return a.Oshash == p.Oshash }) {
			continue
		}
		sc, err := env.Src.SceneByID(ctx, p.SceneID)
		if errors.Is(err, server.ErrNotFound) {
			env.logf("metadata of %s: dropped, the source no longer has its scene", p.Path)
			continue
		}
		if err != nil {
			return nil, err
		}
		if _, ok := fileByOshash(sc, p.Oshash); !ok {
			env.logf("metadata of %s: dropped, scene %s on the source is another video now", p.Path, p.SceneID)
			continue
		}
		out = append(out, Arrival{Oshash: p.Oshash, Source: sc})
	}
	return out, nil
}
