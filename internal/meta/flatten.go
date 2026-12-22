package meta

import (
	"context"
	"fmt"
	"sort"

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

// Flatten makes the server's studio tree match the folders: a studio hangs
// under the nearest brand above it, or under nothing, and the brand_studios hang
// under their brand, which is created if missing. A former parent left
// with no children and nothing of its own is deleted. Without commit it
// only reports.
func Flatten(ctx context.Context, srv server.Server, brands []string, brandStudios map[string][]string, commit bool) (*Flattened, error) {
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
	for _, n := range nodes {
		byID[n.ID] = n
		byKey[plan.Key(n.Name)] = n.ID
	}
	out := &Flattened{}
	parent := map[string]string{}
	formerParents := map[string]bool{}
	for _, n := range nodes {
		parent[n.ID] = n.ParentID
		if n.ParentID != "" {
			formerParents[n.ParentID] = true
		}
	}
	brandID := func(name string) (string, error) {
		if id, ok := byKey[plan.Key(name)]; ok {
			return id, nil
		}
		out.Created = append(out.Created, name)
		id := "new:" + name
		if commit {
			var err error
			if id, err = srv.EnsureStudio(ctx, name, nil, ""); err != nil {
				return "", fmt.Errorf("creating brand %s: %w", name, err)
			}
		}
		byKey[plan.Key(name)] = id
		byID[id] = server.StudioNode{ID: id, Name: name}
		return id, nil
	}
	ids := make([]string, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}
	sort.Slice(ids, func(i, j int) bool { return byID[ids[i]].Name < byID[ids[j]].Name })
	for _, id := range ids {
		n := byID[id]
		want := ""
		if b, ok := claim[plan.Key(n.Name)]; ok && plan.Key(b) != plan.Key(n.Name) {
			if want, err = brandID(b); err != nil {
				return out, err
			}
		} else {
			want = nearestBrand(byID, isBrand, id)
		}
		if want == n.ParentID {
			continue
		}
		out.Relinked = append(out.Relinked, Relink{Studio: n.Name, From: byID[n.ParentID].Name, To: byID[want].Name})
		parent[id] = want
		if commit {
			if err := srv.SetStudioParent(ctx, id, want); err != nil {
				return out, fmt.Errorf("studio %s: %w", n.Name, err)
			}
		}
	}

	children := map[string]int{}
	for _, p := range parent {
		if p != "" {
			children[p]++
		}
	}
	for _, id := range ids {
		n := byID[id]
		if !formerParents[id] || children[id] > 0 || n.Used || isBrand[plan.Key(n.Name)] {
			continue
		}
		out.Deleted = append(out.Deleted, n.Name)
		if commit {
			if err := srv.DeleteStudio(ctx, id); err != nil {
				return out, fmt.Errorf("deleting studio %s: %w", n.Name, err)
			}
		}
	}
	return out, nil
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
