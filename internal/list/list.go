// Package list is the list file: the performers and studios whose files
// belong on the destination. `apograph sync` brings over whatever of theirs
// is new on the source.
package list

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
)

// Entry is one performer or one studio (with its sub-studios).
type Entry struct {
	Performer string `yaml:"performer,omitempty" json:"performer,omitempty"`
	Studio    string `yaml:"studio,omitempty" json:"studio,omitempty"`
	// Fallback is the top folder for scenes with no studio; the default is
	// the entry's own name.
	Fallback          string   `yaml:"fallback,omitempty" json:"fallback,omitempty"`
	ExcludeStudios    []string `yaml:"exclude_studios,omitempty" json:"exclude_studios,omitempty"`
	ExcludePerformers []string `yaml:"exclude_performers,omitempty" json:"exclude_performers,omitempty"`
}

func (e Entry) Name() string {
	if e.Performer != "" {
		return e.Performer
	}
	return e.Studio
}

func (e Entry) Kind() string {
	if e.Performer != "" {
		return "performer"
	}
	return "studio"
}

func (e Entry) String() string { return e.Kind() + " " + e.Name() }

// FallbackFolder is the top folder for the entry's scenes with no studio.
func (e Entry) FallbackFolder() string {
	if e.Fallback != "" {
		return e.Fallback
	}
	return e.Name()
}

func (e Entry) key() string { return e.Kind() + "\x00" + plan.Fold(e.Name()) }

// Excludes reports whether sc is left out of the entry: its studio, or a
// studio above it, or one of its performers is excluded.
func (e Entry) Excludes(sc server.Scene) bool {
	for st := sc.Studio; st != nil; st = st.Parent {
		if hasFold(e.ExcludeStudios, st.Name) {
			return true
		}
	}
	for _, p := range sc.Performers {
		if hasFold(e.ExcludePerformers, p.Name) {
			return true
		}
	}
	return false
}

func hasFold(names []string, name string) bool {
	f := plan.Fold(name)
	for _, n := range names {
		if plan.Fold(n) == f {
			return true
		}
	}
	return false
}

func (e Entry) check() error {
	switch {
	case (e.Performer == "") == (e.Studio == ""):
		return errors.New("give either performer or studio")
	case strings.TrimSpace(e.Name()) != e.Name():
		return fmt.Errorf("%q: leading or trailing spaces", e.Name())
	}
	return nil
}

// Parse reads a list. Unknown fields, entries that are neither or both a
// performer and a studio, and the same name twice are errors.
func Parse(data []byte) ([]Entry, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var entries []Entry
	if err := dec.Decode(&entries); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	seen := map[string]int{}
	for i, e := range entries {
		if err := e.check(); err != nil {
			return nil, fmt.Errorf("entry %d: %w", i+1, err)
		}
		if j, ok := seen[e.key()]; ok {
			return nil, fmt.Errorf("entry %d: %s is entry %d already", i+1, e, j+1)
		}
		seen[e.key()] = i
	}
	return entries, nil
}

// Load reads the list at path. A missing file is an empty list.
func Load(path string) ([]Entry, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	entries, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return entries, nil
}

const header = `# Apograph's list: ` + "`apograph sync`" + ` brings over what is new on the source
# for every entry. An entry is a performer or a studio (sub-studios
# included), with optional fallback, exclude_studios and exclude_performers.
`

// Add appends the entries the list does not have yet, keeping the file's
// comments, and returns them. The file is replaced whole, never half
// written.
func Add(path string, add []Entry) ([]Entry, error) {
	for range 5 {
		added, err := addOnce(path, add)
		if !errors.Is(err, errMeanwhile) {
			return added, err
		}
	}
	return nil, fmt.Errorf("%s: something else keeps changing it", path)
}

// errMeanwhile means the file is not what it was when it was read.
var errMeanwhile = errors.New("the list was changed meanwhile")

func addOnce(path string, add []Entry) ([]Entry, error) {
	data, err := os.ReadFile(path)
	was, there := data, err == nil
	switch {
	case errors.Is(err, os.ErrNotExist):
		data = []byte(header)
	case err != nil:
		return nil, err
	}
	have, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	seen := map[string]bool{}
	for _, e := range have {
		seen[e.key()] = true
	}
	var added []Entry
	for _, e := range add {
		if err := e.check(); err != nil {
			return nil, err
		}
		if !seen[e.key()] {
			seen[e.key()] = true
			added = append(added, e)
		}
	}
	if len(added) == 0 {
		return nil, nil
	}
	text, err := yaml.Marshal(added)
	if err != nil {
		return nil, err
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	data = append(data, text...)
	got, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: cannot append to it (is it a flow-style list?): %w", path, err)
	}
	if len(got) != len(have)+len(added) {
		return nil, fmt.Errorf("%s: cannot append to it (is it a flow-style list?)", path)
	}
	if err := writeFile(path, data, func() error {
		now, err := os.ReadFile(path)
		if (err == nil) != there || !bytes.Equal(now, was) {
			return errMeanwhile
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return added, nil
}

// writeFile replaces the file at path, unless check, asked at the last
// moment, objects.
func writeFile(path string, data []byte, check func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".list-*.yaml")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := check(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Batch is one of promote.py's batches: batches/<name>/selection.json, or
// the selection in a recording of one, <name>.input.json.
type Batch struct {
	Name    string
	Entries []Entry
}

type selection struct {
	Performers []string `json:"performers"`
	Studios    []string `json:"studios"`
	Fallback   *string  `json:"fallback"`
}

const recording = ".input.json"

// ReadBatches reads every batch under dir, in name order. A batch's
// performers come first, and the ones after the first keep the first as
// their fallback, as promote.py placed them.
func ReadBatches(dir string) ([]Batch, error) {
	m, err := filepath.Glob(filepath.Join(dir, "*", "selection.json"))
	if err != nil {
		return nil, err
	}
	recorded, err := filepath.Glob(filepath.Join(dir, "*"+recording))
	if err != nil {
		return nil, err
	}
	m = append(m, recorded...)
	sort.Strings(m)
	var out []Batch
	for _, p := range m {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var sel selection
		name, isRecording := strings.CutSuffix(filepath.Base(p), recording)
		if isRecording {
			err = json.Unmarshal(data, &struct {
				Selection *selection `json:"selection"`
			}{&sel})
		} else {
			name = filepath.Base(filepath.Dir(p))
			err = json.Unmarshal(data, &sel)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		fallback := ""
		if sel.Fallback != nil {
			fallback = *sel.Fallback
		}
		names := append(append([]string{}, sel.Performers...), sel.Studios...)
		if len(names) == 0 {
			continue
		}
		if fallback == "" {
			fallback = names[0]
		}
		b := Batch{Name: name}
		for _, n := range sel.Performers {
			e := Entry{Performer: n}
			if fallback != n {
				e.Fallback = fallback
			}
			b.Entries = append(b.Entries, e)
		}
		for _, n := range sel.Studios {
			b.Entries = append(b.Entries, Entry{Studio: n})
		}
		out = append(out, b)
	}
	return out, nil
}
