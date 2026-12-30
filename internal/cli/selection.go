package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"

	"github.com/spf13/pflag"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/steps"
)

// selFlags are --performer, --studio and --fallback.
type selFlags struct {
	performers []string
	studios    []string
	fallback   string
	// numbers are --entry: places in the list, from 1.
	numbers []int
}

func (s *selFlags) add(f *pflag.FlagSet) {
	f.StringArrayVar(&s.performers, "performer", nil, "select a performer's scenes (repeatable)")
	f.StringArrayVar(&s.studios, "studio", nil, "select a studio's scenes, sub-studios included (repeatable)")
	f.StringVar(&s.fallback, "fallback", "", "top folder for scenes with no studio (default: the first name selected)")
}

// addEntry is for the commands that work on the list's names as well.
func (s *selFlags) addEntry(f *pflag.FlagSet) {
	f.IntSliceVar(&s.numbers, "entry", nil, "select the list's entry with this number, as `apograph list` shows it, with its fallback and excludes (repeatable)")
}

func (s *selFlags) unnamed() bool { return len(s.performers)+len(s.studios) == 0 }

func (s *selFlags) empty() bool { return s.unnamed() && len(s.numbers) == 0 }

// selected is entries, with those --entry names after them.
func (s *selFlags) selected(cfg *config.Config) ([]list.Entry, error) {
	out := s.entries()
	if len(s.numbers) == 0 {
		return out, nil
	}
	all, err := loadList(cfg)
	if err != nil {
		return nil, err
	}
	for _, n := range s.numbers {
		if n < 1 || n > len(all) {
			return nil, fmt.Errorf("--entry %d: the list has entries 1 to %d", n, len(all))
		}
		out = append(out, all[n-1])
	}
	return out, nil
}

// entries turns the flags into list entries. Every performer keeps the
// selection's one fallback folder, as a single run has always placed them.
func (s *selFlags) entries() []list.Entry {
	if s.unnamed() {
		return nil
	}
	fallback := s.fallback
	if fallback == "" {
		fallback = append(append([]string{}, s.performers...), s.studios...)[0]
	}
	var out []list.Entry
	for _, p := range s.performers {
		e := list.Entry{Performer: p}
		if fallback != p {
			e.Fallback = fallback
		}
		out = append(out, e)
	}
	for _, st := range s.studios {
		out = append(out, list.Entry{Studio: st})
	}
	return out
}

// standalone turns the flags into list entries that each stand alone: a
// performer's fallback is its own name unless --fallback says otherwise.
func (s *selFlags) standalone() []list.Entry {
	var out []list.Entry
	for _, p := range s.performers {
		e := list.Entry{Performer: p}
		if s.fallback != p {
			e.Fallback = s.fallback
		}
		out = append(out, e)
	}
	for _, st := range s.studios {
		out = append(out, list.Entry{Studio: st})
	}
	return out
}

// entriesOrList is the flags' selection, or the whole list without one.
func (s *selFlags) entriesOrList(cfg *config.Config) ([]list.Entry, bool, error) {
	if !s.empty() {
		entries, err := s.selected(cfg)
		return entries, false, err
	}
	entries, err := loadList(cfg)
	return entries, true, err
}

func loadList(cfg *config.Config) ([]list.Entry, error) {
	if cfg.List == "" {
		return nil, errors.New("the config sets no list file")
	}
	entries, err := list.Load(cfg.List)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("the list %s is empty: `apograph list add` or a committed `apograph run` adds to it", cfg.List)
	}
	return entries, nil
}

// picked is the scenes some entries select on one server.
type picked struct {
	Inputs []plan.Input
	// Owners maps a scene id to the entries that selected it.
	Owners map[string][]int
	// Missing are the entries the server does not know.
	Missing []list.Entry
}

// selectEntries is the union of the entries' scenes, in id order. A scene
// selected twice keeps the first entry's fallback folder. Names the server
// does not know are errors unless tolerate is set; then they are listed in
// Missing.
func selectEntries(ctx context.Context, srv server.Server, entries []list.Entry, tolerate bool, log io.Writer) (*picked, error) {
	p := &picked{Owners: map[string][]int{}}
	byID := map[string]plan.Input{}
	step := steps.Progress(log, "asking the server for each entry's scenes", len(entries))
	for i, e := range entries {
		step()
		var scenes []server.Scene
		var err error
		if e.Performer != "" {
			scenes, err = srv.ScenesByPerformer(ctx, e.Performer)
		} else {
			scenes, err = srv.ScenesByStudio(ctx, e.Studio)
		}
		if tolerate && errors.Is(err, server.ErrNotFound) {
			p.Missing = append(p.Missing, e)
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, sc := range scenes {
			if e.Excludes(sc) {
				continue
			}
			if _, ok := byID[sc.ID]; !ok {
				byID[sc.ID] = plan.Input{Scene: sc, Fallback: e.FallbackFolder()}
			}
			p.Owners[sc.ID] = append(p.Owners[sc.ID], i)
		}
	}
	for _, in := range byID {
		p.Inputs = append(p.Inputs, in)
	}
	sort.Slice(p.Inputs, func(i, j int) bool {
		a, aerr := strconv.Atoi(p.Inputs[i].Scene.ID)
		b, berr := strconv.Atoi(p.Inputs[j].Scene.ID)
		if aerr == nil && berr == nil {
			return a < b
		}
		return p.Inputs[i].Scene.ID < p.Inputs[j].Scene.ID
	})
	return p, nil
}

// names splits entries into performer and studio names, for the report.
func names(entries []list.Entry) (performers, studios []string) {
	for _, e := range entries {
		if e.Performer != "" {
			performers = append(performers, e.Performer)
		} else {
			studios = append(studios, e.Studio)
		}
	}
	return performers, studios
}
