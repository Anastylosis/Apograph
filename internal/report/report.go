// Package report writes a run's report: what came over, how it was
// identified, and the matches a person should look at.
package report

import (
	"cmp"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Anastylosis/Apograph/internal/meta"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
)

// Run is what the report is written from.
type Run struct {
	Started    time.Time
	Performers []string
	Studios    []string
	Placed     int
	// Renamed is one line per file the replan renamed.
	Renamed []string
	// Meta is the metadata step's result, with the run's destination
	// scenes after it.
	Meta *meta.Result
	// Boxes names the destination's stash-box endpoints.
	Boxes           []server.Box
	UnidentifiedDir string
	Errors          []string
	// Extras are one line each about the steps after the metadata.
	Extras  []string
	Flatten *meta.Flattened
	// Moved is one line about verify and quarantine; Kept are the source
	// files they left in place, each with the reason.
	Moved string
	Kept  []string
	// Same are the files whose scene the destination has in another encode,
	// waiting for a decision, one line each.
	Same []string
	// Replaced are the destination files a better encode replaced.
	Replaced []string
}

func (r *Run) boxName(endpoint string) string {
	for _, b := range r.Boxes {
		if b.Endpoint == endpoint && b.Name != "" {
			return b.Name
		}
	}
	return endpoint
}

// Suspicious are the newly identified scenes that name neither a selected
// performer nor a selected studio: often a bad fingerprint match.
func (r *Run) Suspicious() []meta.Match {
	if r.Meta == nil {
		return nil
	}
	want := map[string]bool{}
	for _, n := range append(slices.Clone(r.Performers), r.Studios...) {
		want[plan.Fold(n)] = true
	}
	scenes := map[string]server.Scene{}
	for _, sc := range r.Meta.Scenes {
		scenes[sc.ID] = sc
	}
	var out []meta.Match
	for _, m := range r.Meta.New {
		sc := scenes[m.SceneID]
		ok := false
		for st := sc.Studio; st != nil && !ok; st = st.Parent {
			ok = want[plan.Fold(st.Name)]
		}
		for _, p := range sc.Performers {
			ok = ok || want[plan.Fold(p.Name)]
		}
		if !ok {
			out = append(out, m)
		}
	}
	return out
}

// Write renders the report as Markdown.
func Write(w io.Writer, r *Run) error {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	list := func(ms []meta.Match, item func(meta.Match) string) {
		if len(ms) == 0 {
			line("- none")
		}
		for _, m := range ms {
			line("- %s", item(m))
		}
		line("")
	}
	line("# Apograph run, %s", r.Started.Local().Format("2006-01-02 15:04"))
	line("")
	line("Selection: performers %s; studios %s.", names(r.Performers), names(r.Studios))
	line("")
	line("- files placed: %d", r.Placed)
	if r.Meta != nil {
		var identified, unnamed int
		byBox := map[string]int{}
		for _, sc := range r.Meta.Scenes {
			if len(sc.StashIDs) > 0 {
				identified++
				byBox[r.boxName(sc.StashIDs[0].Endpoint)]++
			}
			for _, f := range sc.Files {
				if strings.Contains(f.Path, "/"+r.UnidentifiedDir+"/") {
					unnamed++
					break
				}
			}
		}
		type count struct {
			box string
			n   int
		}
		var counts []count
		for box, n := range byBox {
			counts = append(counts, count{box, n})
		}
		slices.SortFunc(counts, func(a, b count) int { return cmp.Or(cmp.Compare(b.n, a.n), strings.Compare(a.box, b.box)) })
		var parts []string
		for _, c := range counts {
			parts = append(parts, fmt.Sprintf("%s %d", c.box, c.n))
		}
		line("- scenes: %d, identified %d (%s), unnamed %d", len(r.Meta.Scenes), identified, strings.Join(parts, ", "), unnamed)
		line("- phashes copied from the source: %d", r.Meta.Phashes)
		if r.Meta.IdentifySkipped != "" {
			line("- identify skipped: %s", r.Meta.IdentifySkipped)
		}
		line("- metadata copied from the source (the stash-boxes could not match): %d; blank scenes filled: %d",
			len(r.Meta.Copied), len(r.Meta.Filled))
	}
	line("- files renamed by the replan: %d", len(r.Renamed))
	for _, x := range r.Extras {
		line("- %s", x)
	}
	if fl := r.Flatten; fl != nil {
		for _, rl := range fl.Relinked {
			line("- flatten: %s: parent %s -> %s", rl.Studio, orNone(rl.From), orNone(rl.To))
		}
		for _, n := range fl.Created {
			line("- flatten: brand %s created", n)
		}
		for _, n := range fl.Deleted {
			line("- flatten: studio %s deleted (left with nothing)", n)
		}
	}
	if r.Moved != "" {
		line("- %s", r.Moved)
	}
	line("")
	if len(r.Renamed) > 0 {
		line("## Renamed")
		line("")
		line("By the destination's own metadata, among all files of the performers and studios that got new ones:")
		line("")
		for _, n := range r.Renamed {
			line("- %s", n)
		}
		line("")
	}
	if len(r.Kept) > 0 {
		line("## Kept on the source")
		line("")
		line("Not verified on the destination, so not quarantined:")
		line("")
		for _, k := range r.Kept {
			line("- %s", k)
		}
		line("")
	}
	if len(r.Replaced) > 0 {
		line("## Replaced on the destination")
		line("")
		line("By a better encode of the same scene. The scenes keep their metadata, and the old files are in the destination's quarantine:")
		line("")
		for _, s := range r.Replaced {
			line("- %s", s)
		}
		line("")
	}
	if len(r.Same) > 0 {
		line("## Same scene, another encode")
		line("")
		line("Neither copied nor quarantined. `same_scene` in the config decides, by oshash:")
		line("")
		for _, s := range r.Same {
			line("- %s", s)
		}
		line("")
	}
	if len(r.Errors) > 0 {
		line("## Problems")
		line("")
		for _, e := range r.Errors {
			line("- %s", e)
		}
		line("")
	}
	if r.Meta != nil {
		line("## Check these")
		line("")
		line("**Newly identified, naming none of the selected performers or studios.** Often a bad fingerprint match; undo with `apograph unmatch ID`:")
		line("")
		list(r.Suspicious(), func(m meta.Match) string {
			return fmt.Sprintf("%s: %s | %s | `%s`", m.SceneID, m.Title, m.Studio, m.Path)
		})
		line("**The destination and the source name different stash-box scenes.** Often a duplicate on the box; the destination's match is kept:")
		line("")
		list(r.Meta.Disagree, func(m meta.Match) string {
			return fmt.Sprintf("%s: %s | destination %v, source %v", m.SceneID, m.Title, m.Dst, m.Src)
		})
		line("**All newly identified** (the source had no stash-box id):")
		line("")
		list(r.Meta.New, func(m meta.Match) string { return fmt.Sprintf("%s: %s | %s", m.SceneID, m.Title, m.Studio) })
		line("**Metadata copied from the source:**")
		line("")
		list(append(slices.Clone(r.Meta.Copied), r.Meta.Filled...), func(m meta.Match) string {
			if m.Title == "" && m.Studio == "" {
				return fmt.Sprintf("%s: `%s`", m.SceneID, path.Base(m.Path))
			}
			return fmt.Sprintf("%s: %s | %s", m.SceneID, m.Title, m.Studio)
		})
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func names(ns []string) string {
	if len(ns) == 0 {
		return "none"
	}
	return strings.Join(ns, ", ")
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
