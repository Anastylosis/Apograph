package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/steps"
)

// The run lock is a file lock on this machine. A run from another machine
// is kept out by a marker in the destination's staging folder, held for as
// long as the run's journal exists.
const markerName = ".apograph-run"

type marker struct {
	Host    string    `json:"host"`
	Journal string    `json:"journal"`
	Command string    `json:"command"`
	Started time.Time `json:"started"`
}

func markerPath(cfg *config.Config) string { return path.Join(cfg.Destination.Staging, markerName) }

// openRun takes the run lock, starts the journal and claims the marker,
// for a command that changes files.
func openRun(ctx context.Context, cmd *cobra.Command, cfg *config.Config, env *steps.Env, command string) error {
	j, err := journal.OpenWait(ctx, cfg.Journal, command, waiting(cmd))
	if err != nil {
		return err
	}
	if err := claimRun(ctx, env.DstFS, markerPath(cfg), j, command); err != nil {
		_ = j.Finish()
		return err
	}
	env.Journal = j
	return nil
}

func claimRun(ctx context.Context, fs files.FS, p string, j *journal.Journal, command string) error {
	host, _ := os.Hostname()
	data, err := json.Marshal(marker{Host: host, Journal: j.Path(), Command: command, Started: time.Now().UTC()})
	if err != nil {
		return err
	}
	if err := fs.MkdirAll(ctx, path.Dir(p)); err != nil {
		return err
	}
	for range 2 {
		err := fs.WriteFile(ctx, p, data)
		if err == nil {
			j.OnFinish(func() { releaseRun(fs, p, j.Path()) })
			return nil
		}
		if !errors.Is(err, files.ErrExist) {
			return fmt.Errorf("run marker: %w", err)
		}
		held, err := readMarker(ctx, fs, p)
		if err != nil {
			return err
		}
		if !held.stale(host) {
			return fmt.Errorf("%s holds %s (%s, started %s); finish or undo that run there, or delete the file if it is gone for good",
				held.Host, p, held.Command, held.Started.Local().Format("2006-01-02 15:04"))
		}
		if err := fs.Remove(ctx, p); err != nil && !errors.Is(err, files.ErrNotExist) {
			return err
		}
	}
	return fmt.Errorf("run marker %s: another run claimed it meanwhile", p)
}

// stale says whether a marker is this machine's, left by a run whose
// journal is gone: undone, or finished while the host was unreachable.
func (m marker) stale(host string) bool {
	if m.Host != host {
		return false
	}
	_, err := os.Stat(m.Journal)
	return errors.Is(err, os.ErrNotExist)
}

func readMarker(ctx context.Context, fs files.FS, p string) (marker, error) {
	data, err := fs.ReadFile(ctx, p)
	if err != nil {
		return marker{}, fmt.Errorf("run marker: %w", err)
	}
	var m marker
	if err := json.Unmarshal(data, &m); err != nil {
		return marker{}, fmt.Errorf("run marker %s is not Apograph's: %w", p, err)
	}
	return m, nil
}

// releaseRun removes the marker if it is still the one of journalPath.
func releaseRun(fs files.FS, p, journalPath string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m, err := readMarker(ctx, fs, p)
	if err != nil || m.Journal != journalPath {
		return
	}
	if host, _ := os.Hostname(); m.Host == host {
		_ = fs.Remove(ctx, p)
	}
}

// markerCheck is doctor's view of the marker.
func markerCheck(ctx context.Context, fs files.FS, p string) string {
	m, err := readMarker(ctx, fs, p)
	if errors.Is(err, files.ErrNotExist) {
		return ""
	}
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("%s holds %s: %s, started %s", m.Host, p, strings.TrimSpace(m.Command), m.Started.Local().Format("2006-01-02 15:04"))
}
