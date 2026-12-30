package meta

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
)

// Relink is one studio whose parent flatten changes; "" is none.
type Relink struct {
	Studio string `json:"studio"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
}

// Flattened is what flatten did, or would do on a dry run.
type Flattened struct {
	Relinked []Relink `json:"relinked,omitempty"`
	// Created are brands made to hold their brand_studios.
	Created []string `json:"created,omitempty"`
	// Deleted are former parents left with nothing.
	Deleted []string `json:"deleted,omitempty"`
}

func (f *Flattened) Empty() bool {
	return len(f.Relinked)+len(f.Created)+len(f.Deleted) == 0
}

// Change is one thing flatten does to the studios.
type Change struct {
	// Do is ChangeCreate, ChangeRelink or ChangeDelete.
	Do string
	// ID and Name are the studio changed; a brand to be created has no id yet.
	ID, Name string
	// The parents of a relinked studio. "" is none; a brand that is still to
	// be created is newBrand and its name.
	FromID, From string
	ToID, To     string
	// left are the children a deleted studio loses first.
	left []string
}

const (
	ChangeCreate = "create"
	ChangeRelink = "relink"
	ChangeDelete = "delete"

	newBrand = "new:"
)

// Flatten makes the server's studio tree match the folders: a studio hangs
// under the nearest brand above it, or under nothing, and the brand_studios hang
// under their brand, which is created if missing. A former parent left
// with no children and nothing of its own is deleted. Without commit it
// only reports.
func Flatten(ctx context.Context, srv server.Server, brands []string, brandStudios map[string][]string, commit bool) (*Flattened, error) {
	changes, err := PlanFlatten(ctx, srv, brands, brandStudios)
	if err != nil {
		return nil, err
	}
	if !commit {
		return flattened(changes), nil
	}
	done, err := CarryFlatten(ctx, srv, changes)
	return flattened(done), err
}

func flattened(changes []Change) *Flattened {
	out := &Flattened{}
	for _, c := range changes {
		switch c.Do {
		case ChangeCreate:
			out.Created = append(out.Created, c.Name)
		case ChangeRelink:
			out.Relinked = append(out.Relinked, Relink{Studio: c.Name, From: c.From, To: c.To})
		case ChangeDelete:
			out.Deleted = append(out.Deleted, c.Name)
		}
	}
	return out
}

// PlanFlatten is what Flatten would do: brands to create, then studios to
// relink, then those to delete.
func PlanFlatten(ctx context.Context, srv server.Server, brands []string, brandStudios map[string][]string) ([]Change, error) {
	nodes, err := srv.Studios(ctx)
	if err != nil {
		return nil, err
	}
	isBrand := map[string]bool{}
	for _, b := range brands {
		isBrand[plan.Key(b)] = true
	}
	claim := map[string]string{}
	for b, subs := range brandStudios {
		for _, sub := range subs {
			claim[plan.Key(sub)] = b
		}
	}
	byID := map[string]server.StudioNode{}
	byKey := map[string]string{}
	children := map[string]int{}
	leaving := map[string][]string{}
	for _, n := range nodes {
		byID[n.ID] = n
		byKey[plan.Key(n.Name)] = n.ID
		if n.ParentID != "" {
			children[n.ParentID]++
		}
	}
	var created, relinked, deleted []Change
	brandID := func(name string) string {
		if id, ok := byKey[plan.Key(name)]; ok {
			return id
		}
		id := newBrand + name
		created = append(created, Change{Do: ChangeCreate, Name: name})
		byKey[plan.Key(name)] = id
		byID[id] = server.StudioNode{ID: id, Name: name}
		return id
	}
	ids := make([]string, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}
	sort.Slice(ids, func(i, j int) bool {
		return cmp.Or(strings.Compare(byID[ids[i]].Name, byID[ids[j]].Name), strings.Compare(ids[i], ids[j])) < 0
	})
	for _, id := range ids {
		n := byID[id]
		want := ""
		if b, ok := claim[plan.Key(n.Name)]; ok && plan.Key(b) != plan.Key(n.Name) {
			want = brandID(b)
		} else {
			want = nearestBrand(byID, isBrand, id)
		}
		if want == n.ParentID {
			continue
		}
		relinked = append(relinked, Change{Do: ChangeRelink, ID: id, Name: n.Name,
			FromID: n.ParentID, From: byID[n.ParentID].Name, ToID: want, To: byID[want].Name})
		if n.ParentID != "" {
			leaving[n.ParentID] = append(leaving[n.ParentID], id)
			children[n.ParentID]--
		}
		if want != "" {
			children[want]++
		}
	}
	for _, id := range ids {
		n := byID[id]
		if len(leaving[id]) == 0 || children[id] > 0 || n.Used || isBrand[plan.Key(n.Name)] {
			continue
		}
		deleted = append(deleted, Change{Do: ChangeDelete, ID: id, Name: n.Name, left: leaving[id]})
	}
	return slices.Concat(created, relinked, deleted), nil
}

// Agreed is what may still be done of changes, a plan made now: those that
// wanted holds just the same. A brand is created only for a studio that
// moves under it, and a studio deleted only once all its children have left.
func Agreed(changes, wanted []Change) []Change {
	same := func(a, b Change) bool {
		return a.Do == b.Do && a.ID == b.ID && a.Name == b.Name && a.FromID == b.FromID && a.From == b.From && a.ToID == b.ToID && a.To == b.To
	}
	moves, under := map[string]bool{}, map[string]bool{}
	for _, c := range changes {
		if c.Do == ChangeRelink && slices.ContainsFunc(wanted, func(w Change) bool { return same(c, w) }) {
			moves[c.ID], under[c.ToID] = true, true
		}
	}
	return slices.DeleteFunc(slices.Clone(changes), func(c Change) bool {
		switch c.Do {
		case ChangeCreate:
			return !under[newBrand+c.Name]
		case ChangeRelink:
			return !moves[c.ID]
		}
		return !slices.ContainsFunc(wanted, func(w Change) bool { return same(c, w) }) ||
			slices.ContainsFunc(c.left, func(id string) bool { return !moves[id] })
	})
}

// CarryFlatten makes the changes PlanFlatten gave, and returns those made
// before anything failed.
func CarryFlatten(ctx context.Context, srv server.Server, changes []Change) ([]Change, error) {
	made := map[string]string{}
	for i, c := range changes {
		var err error
		switch c.Do {
		case ChangeCreate:
			var id string
			if id, err = srv.EnsureStudio(ctx, c.Name, nil, ""); err != nil {
				err = fmt.Errorf("creating brand %s: %w", c.Name, err)
			}
			made[newBrand+c.Name] = id
		case ChangeRelink:
			to := c.ToID
			if id, ok := made[to]; ok {
				to = id
			}
			if err = srv.SetStudioParent(ctx, c.ID, to); err != nil {
				err = fmt.Errorf("studio %s: %w", c.Name, err)
			}
		case ChangeDelete:
			if err = srv.DeleteStudio(ctx, c.ID); err != nil {
				err = fmt.Errorf("deleting studio %s: %w", c.Name, err)
			}
		}
		if err != nil {
			return changes[:i], err
		}
	}
	return changes, nil
}

// nearestBrand is the closest brand above the studio, as the planner nests
// it; "" when there is none.
func nearestBrand(byID map[string]server.StudioNode, isBrand map[string]bool, id string) string {
	seen := map[string]bool{id: true}
	for p := byID[id].ParentID; p != "" && !seen[p]; p = byID[p].ParentID {
		seen[p] = true
		if isBrand[plan.Key(byID[p].Name)] {
			return p
		}
	}
	return ""
}
