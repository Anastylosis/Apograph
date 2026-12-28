package cli

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/Anastylosis/Apograph/internal/list"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/memserver"
)

func TestSelectEntries(t *testing.T) {
	srv := memserver.New()
	network := srv.AddStudio("Example Network", "")
	sub := srv.AddStudio("Example Sub", network)
	woman := srv.AddPerformer("Example Woman", "FEMALE")
	other := srv.AddPerformer("Example Other", "FEMALE")
	man := srv.AddPerformer("Example Man", "MALE")
	solo := srv.AddScene(server.Scene{Title: "Solo"}, "", []string{woman}, nil)
	both := srv.AddScene(server.Scene{Title: "Both"}, "", []string{woman, other}, nil)
	inSub := srv.AddScene(server.Scene{Title: "In Sub"}, sub, []string{woman}, nil)
	withMan := srv.AddScene(server.Scene{Title: "With Man"}, network, []string{other, man}, nil)

	entries := []list.Entry{
		{Performer: "Example Woman", ExcludeStudios: []string{"Example Network"}},
		{Performer: "Example Other", Fallback: "Elsewhere"},
		{Studio: "Example Network", ExcludePerformers: []string{"Example Man"}},
		{Performer: "Example Gone"},
	}
	ctx := context.Background()
	if _, err := selectEntries(ctx, srv, entries, false, nil); !errors.Is(err, server.ErrNotFound) {
		t.Fatalf("a missing name without tolerate: %v", err)
	}
	p, err := selectEntries(ctx, srv, entries, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, in := range p.Inputs {
		got[in.Scene.ID] = in.Fallback
	}
	want := map[string]string{solo: "Example Woman", both: "Example Woman", withMan: "Elsewhere", inSub: "Example Network"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("fallbacks %v, want %v", got, want)
	}
	owners := map[string][]int{solo: {0}, both: {0, 1}, withMan: {1}, inSub: {2}}
	if !reflect.DeepEqual(p.Owners, owners) {
		t.Errorf("owners %v, want %v", p.Owners, owners)
	}
	if len(p.Missing) != 1 || p.Missing[0].Performer != "Example Gone" {
		t.Errorf("missing %v", p.Missing)
	}
}

func TestFlagEntries(t *testing.T) {
	s := selFlags{performers: []string{"A", "B"}, studios: []string{"S"}}
	want := []list.Entry{{Performer: "A"}, {Performer: "B", Fallback: "A"}, {Studio: "S"}}
	if got := s.entries(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
	if got := s.standalone(); !reflect.DeepEqual(got, []list.Entry{{Performer: "A"}, {Performer: "B"}, {Studio: "S"}}) {
		t.Errorf("standalone %+v", got)
	}
	s.fallback = "F"
	if got := s.standalone(); got[0].Fallback != "F" || got[1].Fallback != "F" {
		t.Errorf("standalone with --fallback %+v", got)
	}
	s = selFlags{studios: []string{"S"}, fallback: "F"}
	if got := s.entries(); !reflect.DeepEqual(got, []list.Entry{{Studio: "S"}}) {
		t.Errorf("got %+v", got)
	}
}
