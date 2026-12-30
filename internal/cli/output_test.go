package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// settled is out with what differs from run to run replaced.
func (w *world) settled(out string) string {
	local := filepath.FromSlash(w.dir + "/") // the journal's paths are this computer's
	out = strings.ReplaceAll(out, strings.ReplaceAll(local, `\`, `\\`), "DIR/")
	out = strings.ReplaceAll(out, local, "DIR/")
	out = strings.ReplaceAll(out, w.dir, "DIR")
	out = regexp.MustCompile(`[\d.]+ ms`).ReplaceAllString(out, "N ms")
	return regexp.MustCompile(`[\d.]+ \w+ free`).ReplaceAllString(out, "N free")
}

// The commands `apograph mcp` shares its code with print what they always have.
func TestOutputs(t *testing.T) {
	// On Windows newWorld changes the working folder.
	golden, err := filepath.Abs(filepath.Join("testdata", "outputs.txt"))
	if err != nil {
		t.Fatal(err)
	}
	w := newWorld(t)
	w.write("curated/videos/keep.txt", "x")
	w.write("curated/incoming/keep.txt", "x")
	w.write("catchall/.quarantine/2020-01-02/Videos/a.mp4", "12345")
	w.write("list.yaml", "- performer: Ada\n- studio: Nobody\n- performer: Nobody\n")
	var got strings.Builder
	for _, args := range [][]string{
		words("doctor"), words("--json doctor"), words("plan --side source"), words("--json plan --side source --performer Ada"),
		words("quarantine"), words("--json quarantine"),
	} {
		got.WriteString("$ " + strings.Join(args, " ") + "\n" + w.settled(w.ok(args)))
	}
	if os.Getenv("UPDATE_OUTPUTS") != "" {
		_ = os.MkdirAll(filepath.Dir(golden), 0o755)
		if err := os.WriteFile(golden, []byte(got.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Errorf("got\n%s\nwant\n%s", got.String(), want)
	}
}
