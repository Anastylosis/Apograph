package meta

import (
	"context"
	"reflect"
	"testing"

	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/memserver"
)

func TestFlatten(t *testing.T) {
	srv := memserver.New()
	network := srv.AddStudio("Example Network", "")
	holding := srv.AddStudio("Example Holding", "")
	used := srv.AddStudio("Example Used Parent", "")
	sub := srv.AddStudio("Example Sub", network)
	solo := srv.AddStudio("Example Solo", holding)
	claimed := srv.AddStudio("Example Claimed", holding)
	kid := srv.AddStudio("Example Kid", used)
	for _, st := range []string{sub, solo, claimed, kid, used} {
		srv.AddScene(server.Scene{Title: "x"}, st, nil, nil)
	}
	brands := []string{"Example Network", "Example Brand"}
	claims := map[string][]string{"Example Brand": {"Example Claimed"}}
	ctx := context.Background()

	dry, err := Flatten(ctx, srv, brands, claims, false)
	if err != nil {
		t.Fatal(err)
	}
	want := &Flattened{
		Relinked: []Relink{
			{Studio: "Example Claimed", From: "Example Holding", To: "Example Brand"},
			{Studio: "Example Kid", From: "Example Used Parent"},
			{Studio: "Example Solo", From: "Example Holding"},
		},
		Created: []string{"Example Brand"},
		Deleted: []string{"Example Holding"},
	}
	if !reflect.DeepEqual(dry, want) {
		t.Fatalf("dry run %+v", dry)
	}
	if nodes, _ := srv.Studios(ctx); len(nodes) != 7 {
		t.Fatalf("the dry run changed the studios: %+v", nodes)
	}

	done, err := Flatten(ctx, srv, brands, claims, true)
	if err != nil || !reflect.DeepEqual(done, want) {
		t.Fatalf("commit %+v %v", done, err)
	}
	parents := map[string]string{}
	nodes, _ := srv.Studios(ctx)
	names := map[string]string{}
	for _, n := range nodes {
		names[n.ID] = n.Name
	}
	for _, n := range nodes {
		parents[n.Name] = names[n.ParentID]
	}
	wantParents := map[string]string{
		"Example Network": "", "Example Brand": "", "Example Used Parent": "",
		"Example Sub": "Example Network", "Example Solo": "", "Example Claimed": "Example Brand", "Example Kid": "",
	}
	if !reflect.DeepEqual(parents, wantParents) {
		t.Fatalf("after: %v", parents)
	}
	if again, _ := Flatten(ctx, srv, brands, claims, true); !again.Empty() {
		t.Fatalf("not idempotent: %+v", again)
	}
}

// Brand > Network > Studio: the studio hangs under the brand, as the
// planner files it, and the emptied network goes.
func TestFlattenThreeLevels(t *testing.T) {
	srv := memserver.New()
	brand := srv.AddStudio("Example Brand", "")
	network := srv.AddStudio("Example Network", brand)
	studio := srv.AddStudio("Example Studio", network)
	srv.AddScene(server.Scene{Title: "x"}, studio, nil, nil)
	f, err := Flatten(context.Background(), srv, []string{"Example Brand"}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Relinked) != 1 || f.Relinked[0] != (Relink{Studio: "Example Studio", From: "Example Network", To: "Example Brand"}) ||
		len(f.Deleted) != 1 || f.Deleted[0] != "Example Network" {
		t.Fatalf("%+v", f)
	}
}
