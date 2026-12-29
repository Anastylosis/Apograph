package steps

import (
	"math"
	"path"
	"slices"
	"strings"

	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
)

// newcomer is a file only the source has, on its way to be compared with
// the others.
type newcomer struct {
	row    plan.Row
	file   server.File
	ids    []server.StashID
	encode Encode
}

// alike says whether two new files are encodes of one scene, by the rules
// that hold between a new file and the destination's, and how far apart
// their phashes are.
func (env *Env) alike(a, b newcomer) (id string, distance int, ok bool) {
	i := slices.IndexFunc(a.ids, func(x server.StashID) bool {
		return slices.ContainsFunc(b.ids, func(y server.StashID) bool { return x.ID == y.ID })
	})
	// The same file twice is no second encode: the next run finds the one
	// left on the destination, and checks it as such.
	if a.row.Oshash == b.row.Oshash {
		return "", 0, false
	}
	if i < 0 {
		return "", phashDistance(a.file.Phash, b.file.Phash), lookAlike(a.file, b.file, a.ids, b.ids)
	}
	if a.file.Duration > 0 && b.file.Duration > 0 && math.Abs(a.file.Duration-b.file.Duration) > env.Rules.DurationTolerance {
		return "", 0, false
	}
	distance = phashDistance(a.file.Phash, b.file.Phash)
	return a.ids[i].ID, distance, distance <= maxPhashDistance
}

// newTwins compares the files only the source has with each other. Of
// several encodes of one scene the best comes over, and the others are
// settled against it as if the destination had it already: they join same.
func (env *Env) newTwins(rows []plan.Row, inputs []plan.Input, same map[string]*SameScene) {
	scenes := map[string]server.Scene{}
	for _, in := range inputs {
		scenes[in.Scene.ID] = in.Scene
	}
	var all []newcomer
	for _, r := range rows {
		// A file whose keep_destination names one the destination lacks may
		// mean another new file.
		if s := same[r.Src]; s != nil && s.Destination.Path != "" || slices.Contains(env.Same.KeepBoth, r.Oshash) {
			continue
		}
		sc := scenes[r.SceneID]
		i := slices.IndexFunc(sc.Files, func(f server.File) bool { return f.Path == r.ServerPath })
		if i < 0 {
			continue
		}
		f := sc.Files[i]
		f.Oshash = r.Oshash
		all = append(all, newcomer{r, f, sc.StashIDs, encodeOf(f, r.Src)})
	}
	slices.SortStableFunc(all, func(a, b newcomer) int { return strings.Compare(a.row.Src, b.row.Src) })
	for len(all) > 0 {
		first := env.leader(all)
		lead := all[first]
		if same[lead.row.Src] != nil {
			// It waits for a decision itself, so nothing goes by it.
			all = slices.Delete(all, first, first+1)
			continue
		}
		var rest []newcomer
		for i, n := range all {
			if i == first {
				continue
			}
			id, distance, ok := env.alike(n, lead)
			if !ok {
				rest = append(rest, n)
				continue
			}
			if s := env.beside(n, lead, id, distance); s.Decision != KeepBoth {
				same[n.row.Src] = s
			}
		}
		all = rest
	}
}

// leader is the file of all that comes over first: one no other of its
// scene is preferred to. What the config says about single files goes before
// what looks better.
func (env *Env) leader(all []newcomer) int {
	rank := func(n newcomer) int {
		switch {
		case slices.Contains(env.Same.KeepSource, n.row.Oshash):
			return 2
		case env.Same.KeepDestination[n.row.Oshash] != "":
			return 0
		}
		return 1
	}
	best := 0
	for i := 1; i < len(all); i++ {
		if _, _, ok := env.alike(all[i], all[best]); !ok {
			continue
		}
		a, b := rank(all[i]), rank(all[best])
		if a > b || a == b && preferred(all[i].encode, all[best].encode) {
			best = i
		}
	}
	return best
}

// beside settles n against lead, which comes over in this run.
func (env *Env) beside(n, lead newcomer, id string, distance int) *SameScene {
	s := &SameScene{
		New: true, with: lead.row.Src, Source: n.encode, Destination: lead.encode,
		StashID: id, LooksOnly: id == "", PhashDistance: distance, phash: n.file.Phash, row: n.row,
	}
	s.Destination.Path = lead.row.Dst
	s.Better, s.Why = better(s.Source, s.Destination)
	env.settle(s)
	switch {
	case s.Decision == KeepSource, s.Decision == Ask && s.Better == "source":
		s.Decision, s.Problem = Ask, "another file of the scene, which the config prefers, comes over in this run; the next run compares this one with it"
	case s.Decision == KeepDestination && s.Kept != lead.row.Oshash:
		s.Problem = "keep_destination names " + s.Kept + ", which is neither on the destination nor coming over"
	}
	return s
}

// settleNew finishes the new pairs once the names are planned: where the
// file that comes over goes, or that it does not.
func (sel *Selection) settleNew() {
	items := map[string]*Item{}
	for i := range sel.Items {
		items[sel.Items[i].Src] = &sel.Items[i]
	}
	for i := range sel.Same {
		s := &sel.Same[i]
		if !s.New {
			continue
		}
		it := items[s.with]
		if it == nil {
			continue
		}
		s.Destination.Path = it.Dst
		if it.Conflict != "" {
			s.Decision, s.Problem = Ask, "the file to keep instead, "+it.Src+", cannot come over: "+it.Conflict
		}
	}
}

// ReplacedTwins takes out of rows, files the destination already has, those
// that are the very file one of items replaces there: once it is gone, the
// new file is what stands in for them.
func ReplacedTwins(rows []plan.Row, items []*Item) (rest []plan.Row, twins []SameScene) {
	by := map[string]*Item{}
	for _, it := range items {
		if it.Replaces != nil && it.Conflict == "" {
			by[it.Replaces.Destination.Oshash] = it
		}
	}
	for _, r := range rows {
		it := by[r.Oshash]
		if it == nil || r.Oshash == "" {
			rest = append(rest, r)
			continue
		}
		twins = append(twins, SameScene{
			New: true, with: it.Src, Decision: KeepDestination, Kept: it.Oshash, row: r,
			Source: Encode{Path: r.Src, Oshash: r.Oshash, Size: r.Size}, Destination: Encode{Path: it.Dst, Oshash: it.Oshash},
		})
	}
	return rest, twins
}

// Renamed is a destination file the server lists under a name it no longer
// has.
type Renamed struct {
	// Source is the file on the source, left alone until the server knows.
	Source string `json:"source"`
	Listed string `json:"listed_as"`
	OnDisk string `json:"on_disk_as"`
}

// Folder is what the destination server should scan.
func (r Renamed) Folder() string { return path.Dir(r.OnDisk) }
