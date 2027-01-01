package steps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Anastylosis/Apograph/internal/files"
)

// restoredDir is the folder of the source's quarantine with a note for each
// file that was restored from it, named after its oshash. Runs leave those
// files alone: somebody wanted them back.
const restoredDir = "restored"

// RestoredFile is such a note.
type RestoredFile struct {
	Oshash string `json:"oshash"`
	// Path is where it went back to on the source host.
	Path string    `json:"path"`
	Time time.Time `json:"restored"`
}

func restoredNote(quarantine, oshash string) string {
	return path.Join(quarantine, restoredDir, oshash+".json")
}

// restoredHashes are the oshashes of the files restored to the source.
func restoredHashes(ctx context.Context, fs files.FS, quarantine string) ([]string, error) {
	if quarantine == "" {
		return nil, nil
	}
	entries, err := fs.ReadDir(ctx, path.Join(quarantine, restoredDir))
	if errors.Is(err, files.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the notes on restored files: %w", err)
	}
	var out []string
	for _, e := range entries {
		if h, ok := strings.CutSuffix(e.Name, ".json"); ok && !e.IsDir {
			out = append(out, h)
		}
	}
	return out, nil
}

// RestoredFiles lists the files restored to the source, by path.
func RestoredFiles(ctx context.Context, fs files.FS, quarantine string) ([]RestoredFile, error) {
	hashes, err := restoredHashes(ctx, fs, quarantine)
	if err != nil {
		return nil, err
	}
	out := make([]RestoredFile, len(hashes))
	err = each(ctx, lookers, len(hashes), func(i int) error {
		p := restoredNote(quarantine, hashes[i])
		data, err := fs.ReadFile(ctx, p)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &out[i]); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		// The name is what runs go by.
		out[i].Oshash = hashes[i]
		return nil
	})
	slices.SortFunc(out, func(a, b RestoredFile) int { return strings.Compare(a.Path, b.Path) })
	return out, err
}

// Release deletes the note of a restored file: runs treat it as any other
// again.
func Release(ctx context.Context, fs files.FS, quarantine, oshash string) error {
	return fs.Remove(ctx, restoredNote(quarantine, oshash))
}

// noteRestored writes the note of a file just restored to the source,
// journaled, so an undo takes it back with the file.
func (env *Env) noteRestored(ctx context.Context, p string) error {
	if env.Quarantine == "" {
		return nil
	}
	h, err := files.Oshash(ctx, env.SrcFS, p)
	if err != nil {
		return fmt.Errorf("the next move run will take %s again: %w", p, err)
	}
	data, err := json.Marshal(RestoredFile{Oshash: h, Path: p, Time: time.Now().UTC()})
	if err != nil {
		return err
	}
	err = env.Journal.Write(ctx, env.quarantineSide(), env.SrcFS, restoredNote(env.Quarantine, h), data)
	if errors.Is(err, files.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("the next move run will take %s again: %w", p, err)
	}
	return nil
}
