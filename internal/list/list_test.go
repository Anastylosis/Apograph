package list

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Anastylosis/Apograph/internal/server"
)

func TestParse(t *testing.T) {
	good := `
- performer: Example Woman
  fallback: Example
- studio: Example Network
  exclude_studios: [Example Sub]
  exclude_performers: [Example Man]
`
	got, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Performer: "Example Woman", Fallback: "Example"},
		{Studio: "Example Network", ExcludeStudios: []string{"Example Sub"}, ExcludePerformers: []string{"Example Man"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if got, err := Parse([]byte("# only a comment\n")); err != nil || got != nil {
		t.Fatalf("comment only: %v %v", got, err)
	}
	for name, bad := range map[string]string{
		"both":      "- {performer: A, studio: B}\n",
		"neither":   "- {fallback: A}\n",
		"unknown":   "- {performer: A, exclude: [B]}\n",
		"twice":     "- performer: Ä\n- performer: ä\n",
		"spaces":    "- performer: 'A '\n",
		"not alist": "performer: A\n",
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := Parse([]byte("- performer: A\n- studio: A\n")); err != nil {
		t.Errorf("a performer and a studio of one name: %v", err)
	}
}

func TestAdd(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "list.yaml")
	if got, err := Load(p); err != nil || got != nil {
		t.Fatalf("missing file: %v %v", got, err)
	}
	added, err := Add(p, []Entry{{Performer: "Example Woman"}, {Studio: "Example Studio"}, {Performer: "example woman"}})
	if err != nil || len(added) != 2 {
		t.Fatalf("added %v: %v", added, err)
	}
	if err := os.WriteFile(p, append(must(os.ReadFile(p)), "# mine\n- studio: Hand Added"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	added, err = Add(p, []Entry{{Studio: "EXAMPLE STUDIO"}, {Performer: "Other", Fallback: "Example Woman"}})
	if err != nil || !reflect.DeepEqual(added, []Entry{{Performer: "Other", Fallback: "Example Woman"}}) {
		t.Fatalf("second add %v: %v", added, err)
	}
	data := string(must(os.ReadFile(p)))
	if !strings.HasPrefix(data, "# Apograph's list") || !strings.Contains(data, "# mine\n") {
		t.Errorf("comments lost:\n%s", data)
	}
	if st, _ := os.Stat(p); runtime.GOOS != "windows" && st.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", st.Mode())
	}
	got, err := Load(p)
	if err != nil || len(got) != 4 || got[2].Studio != "Hand Added" || got[3].Fallback != "Example Woman" {
		t.Fatalf("%+v %v", got, err)
	}
	if added, err := Add(p, []Entry{{Performer: "Example Woman"}}); err != nil || added != nil {
		t.Fatalf("nothing new: %v %v", added, err)
	}

	flow := filepath.Join(t.TempDir(), "flow.yaml")
	if err := os.WriteFile(flow, []byte("[{performer: A}]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(flow, []Entry{{Performer: "B"}}); err == nil {
		t.Error("appended to a flow-style list")
	}
	if string(must(os.ReadFile(flow))) != "[{performer: A}]" {
		t.Error("flow-style list changed")
	}
}

func TestExcludes(t *testing.T) {
	e := Entry{Performer: "Example Woman", ExcludeStudios: []string{"example network"}, ExcludePerformers: []string{"Example Man"}}
	net := &server.Studio{Name: "Example Network"}
	cases := []struct {
		sc   server.Scene
		want bool
	}{
		{server.Scene{}, false},
		{server.Scene{Studio: &server.Studio{Name: "Other"}}, false},
		{server.Scene{Studio: net}, true},
		{server.Scene{Studio: &server.Studio{Name: "Sub", Parent: net}}, true},
		{server.Scene{Performers: []server.Performer{{Name: "Example Woman"}, {Name: "EXAMPLE MAN"}}}, true},
	}
	for i, c := range cases {
		if got := e.Excludes(c.sc); got != c.want {
			t.Errorf("case %d: %v", i, got)
		}
	}
}

func TestReadBatches(t *testing.T) {
	dir := t.TempDir()
	put := func(name, sel string) {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, "selection.json"), []byte(sel), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("b", `{"performers": ["Example Woman", "Example Two"], "studios": ["Example Studio"], "fallback": null}`)
	put("a", `{"performers": [], "studios": ["Example Network"], "fallback": null}`)
	put("c", `{"performers": ["Example Three"], "studios": [], "fallback": "Example Folder"}`)
	put("empty", `{"performers": [], "studios": []}`)
	if err := os.MkdirAll(filepath.Join(dir, "no-selection"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "d.input.json"), []byte(`{"batch": "d", "selection": {"performers": ["Example Four"], "studios": [], "fallback": null}, "calls": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "none.input.json"), []byte(`{"selection": null}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadBatches(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []Batch{
		{"a", []Entry{{Studio: "Example Network"}}},
		{"b", []Entry{{Performer: "Example Woman"}, {Performer: "Example Two", Fallback: "Example Woman"}, {Studio: "Example Studio"}}},
		{"c", []Entry{{Performer: "Example Three", Fallback: "Example Folder"}}},
		{"d", []Entry{{Performer: "Example Four"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	put("bad", `{`)
	if _, err := ReadBatches(dir); err == nil {
		t.Error("bad JSON read")
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}
