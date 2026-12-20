package plan_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	stashgo "github.com/Anastylosis/stash-go"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server/stash"
)

// The golden fixtures are recorded runs of the planner this one replaces:
// real library data, so they live outside the repository. Each
// <batch>.input.json holds its arguments and every response it read;
// <batch>.expected.tsv is the plan it wrote. layout.yaml beside them holds
// the rules they were made with.

type call struct {
	URL       string          `json:"url"`
	Query     string          `json:"query"`
	Variables json.RawMessage `json:"variables"`
	Response  json.RawMessage `json:"response"`
}

type fixture struct {
	Argv  []string `json:"argv"`
	Calls []call   `json:"calls"`
}

func flag(argv []string, name string) []string {
	var out []string
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == name {
			out = append(out, argv[i+1])
		}
	}
	return out
}

func TestGolden(t *testing.T) {
	dir := os.Getenv("APOGRAPH_FIXTURES")
	if dir == "" {
		t.Skip("APOGRAPH_FIXTURES not set")
	}
	cfg, err := config.Load(filepath.Join(dir, "layout.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	rules, err := plan.RulesFrom(cfg.Layout)
	if err != nil {
		t.Fatal(err)
	}
	inputs, _ := filepath.Glob(filepath.Join(dir, "*.input.json"))
	if len(inputs) == 0 {
		t.Fatalf("no fixtures in %s", dir)
	}
	for _, in := range inputs {
		batch := strings.TrimSuffix(filepath.Base(in), ".input.json")
		t.Run(batch, func(t *testing.T) { golden(t, rules, in, strings.TrimSuffix(in, ".input.json")+".expected.tsv") })
	}
}

func golden(t *testing.T, rules plan.Rules, inPath, wantPath string) {
	raw, err := os.ReadFile(inPath)
	if err != nil {
		t.Fatal(err)
	}
	var fx fixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	srcMap := flag(fx.Argv, "--src-map")[0]
	from, to, _ := strings.Cut(srcMap, "=")
	paths, err := pathmap.New(map[string]string{from: to})
	if err != nil {
		t.Fatal(err)
	}
	fallback := append(flag(fx.Argv, "--fallback-folder"), append(flag(fx.Argv, "--performer"), flag(fx.Argv, "--studio")...)...)[0]

	var inputs []plan.Input
	durs := map[string]int{}
	for _, c := range fx.Calls {
		switch {
		case strings.Contains(c.Query, "findScenes(ids:"):
			var r struct {
				FindScenes struct{ Scenes []stashgo.Scene } `json:"findScenes"`
			}
			if err := json.Unmarshal(c.Response, &r); err != nil {
				t.Fatal(err)
			}
			for _, sc := range r.FindScenes.Scenes {
				inputs = append(inputs, plan.Input{Scene: stash.SceneFrom(sc), Fallback: fallback})
			}
		case strings.Contains(c.Query, "findScene(id:"):
			var v struct{ I string }
			var r struct {
				FindScene *struct{ Duration int } `json:"findScene"`
			}
			if err := json.Unmarshal(c.Variables, &v); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(c.Response, &r); err != nil {
				t.Fatal(err)
			}
			if r.FindScene != nil {
				durs[v.I] = r.FindScene.Duration
			}
		}
	}
	asked := map[string]bool{}
	durations := func(_ context.Context, _ string, ids []string) (map[string]int, error) {
		for _, id := range ids {
			asked[id] = true
		}
		return durs, nil
	}

	p, err := plan.Make(context.Background(), rules, paths, inputs, durations)
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := p.WriteTSV(&got); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatal(firstDiff(got.String(), string(want)))
	}
	for id := range durs {
		if !asked[id] {
			t.Errorf("the recorded run looked up %s; this one did not", id)
		}
	}
}

func firstDiff(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < len(g) || i < len(w); i++ {
		var gl, wl string
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if gl != wl {
			return fmt.Sprintf("line %d (of %d got, %d want)\n got: %q\nwant: %q", i+1, len(g), len(w), gl, wl)
		}
	}
	return "equal?"
}
