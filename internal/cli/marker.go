package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/journal"
	"github.com/Anastylosis/Apograph/internal/steps"
)

// The run lock is a file lock on this machine. A run from another machine
// is kept out by a marker in the destination's staging folder, and one that
// takes files off the source by another in the source's quarantine, so runs
// with different destinations do not take the same files. Both are held for
// as long as the run's journal exists.
const markerName = ".apograph-run"

type marker struct {
	Host string `json:"host"`
	// Machine tells apart machines that share a host name.
	Machine string    `json:"machine"`
	Journal string    `json:"journal"`
	Command string    `json:"command"`
	Started time.Time `json:"started"`
}

// markerAt is where a side's marker goes.
type markerAt struct {
	side string
	ssh  config.SSH
	path string
}

func markers(cfg *config.Config) []markerAt {
	var out []markerAt
	if cfg.Destination.Staging != "" {
		out = append(out, markerAt{"destination", cfg.Destination.SSH, path.Join(cfg.Destination.Staging, markerName)})
	}
	if cfg.Quarantine.Dir != "" {
		out = append(out, markerAt{"source", cfg.Source.SSH, path.Join(cfg.Quarantine.Dir, markerName)})
	}
	return out
}

// markerHeld says who holds a marker on either side; "" when nobody does.
func markerHeld(ctx context.Context, cfg *config.Config, env *steps.Env) string {
	for _, m := range markers(cfg) {
		if held := markerCheck(ctx, env.Side(m.side), m.path, false); held != "" {
			return held
		}
	}
	return ""
}

// openRun takes the run lock, starts the journal and claims the markers,
// for a command that changes files: the source's only with source, when it
// moves files there. waiting is called when another run has
// the lock and this one waits for it; nil means not to wait.
func openRun(ctx context.Context, cfg *config.Config, env *steps.Env, command string, source bool, waiting func()) error {
	open := func() (*journal.Journal, error) { return journal.Open(cfg.Journal, command) }
	if waiting != nil {
		open = func() (*journal.Journal, error) { return journal.OpenWait(ctx, cfg.Journal, command, waiting) }
	}
	j, err := open()
	if err != nil {
		return err
	}
	for _, m := range markers(cfg) {
		if m.side == "source" && !source {
			continue
		}
		if err := claimRun(ctx, env.Side(m.side), m.path, j, command); err != nil {
			_ = j.Finish()
			return err
		}
	}
	env.Journal = j
	return nil
}

// heldError is another computer's run holding the marker.
type heldError struct{ say string }

func (e *heldError) Error() string { return e.say }

func claimRun(ctx context.Context, fs files.FS, p string, j *journal.Journal, command string) error {
	host, _ := os.Hostname()
	machine, err := machineID(filepath.Dir(j.Path()))
	if err != nil {
		return err
	}
	data, err := json.Marshal(marker{Host: host, Machine: machine, Journal: j.Path(), Command: command, Started: time.Now().UTC()})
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
		if !held.stale(machine) {
			return &heldError{fmt.Sprintf("%s holds %s (%s, started %s); finish or undo that run there, or delete the file if it is gone for good",
				held.Host, p, held.Command, held.Started.Local().Format("2006-01-02 15:04"))}
		}
		if err := fs.Remove(ctx, p); err != nil && !errors.Is(err, files.ErrNotExist) {
			return err
		}
	}
	return fmt.Errorf("run marker %s: another run claimed it meanwhile", p)
}

// stale says whether a marker is this machine's, left by a run whose
// journal is gone: undone, or finished while the host was unreachable.
func (m marker) stale(machine string) bool {
	if m.Machine == "" || m.Machine != machine {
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
	if machine, err := machineID(filepath.Dir(journalPath)); err == nil && m.Machine == machine {
		_ = fs.Remove(ctx, p)
	}
}

// machineID is a random id kept beside the journals, made on first use.
func machineID(dir string) (string, error) {
	p := filepath.Join(dir, "machine-id")
	if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return strings.TrimSpace(string(b)), nil
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	id := hex.EncodeToString(buf)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		b, rerr := os.ReadFile(p)
		return strings.TrimSpace(string(b)), rerr
	}
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(id + "\n"); err != nil {
		_ = f.Close()
		return "", err
	}
	return id, f.Close()
}

// markerCheck is doctor's view of the marker. With nameless it does not say
// which computer holds it.
func markerCheck(ctx context.Context, fs files.FS, p string, nameless bool) string {
	m, err := readMarker(ctx, fs, p)
	if errors.Is(err, files.ErrNotExist) {
		return ""
	}
	if err != nil {
		return err.Error()
	}
	if nameless {
		m.Host = "a computer"
	}
	return fmt.Sprintf("%s holds %s: %s, started %s", m.Host, p, strings.TrimSpace(m.Command), m.Started.Local().Format("2006-01-02 15:04"))
}
