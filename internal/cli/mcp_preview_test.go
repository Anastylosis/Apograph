package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/shared/bytesize"
)

func (l *mcpLab) previewOf(in margs) *mcpPreview {
	l.t.Helper()
	j := into[mcpJob](l, toolPreview, in)
	if j.State != "finished" || j.Preview == nil {
		l.t.Fatalf("%+v", j)
	}
	return j.Preview
}

func (p *mcpPreview) what() string {
	n := map[string]int{}
	for _, r := range p.Rows {
		n[r.What]++
	}
	return strings.TrimPrefix(fmt.Sprint(n), "map")
}

// The preview and `apograph run` without --commit say the same.
func TestMCPPreviewIsTheDryRun(t *testing.T) {
	twins := func(rules string) func(*testing.T) *world {
		return func(t *testing.T) *world {
			w, src, dst := newTwins(t)
			w.set("mode: move\n", "mode: move\nsame_scene: "+strings.NewReplacer("SRC", src, "DST", dst).Replace(rules)+"\n")
			return w
		}
	}
	placed := func(t *testing.T) *world {
		w := newWorld(t)
		w.ok(words("run --performer Ada --commit --copy"))
		w.addSource("Solo/four.mp4", server.Scene{Title: "Four", Date: "2022-02-02"}, w.solo)
		return w
	}
	for name, c := range map[string]struct {
		world func(*testing.T) *world
		what  string
	}{
		"all new":      {newWorld, "[comes:3]"},
		"undecided":    {twins("{mode: ask}"), "[comes:2 needs_decision:1]"},
		"other kept":   {twins("{mode: ask, keep_destination: {SRC: DST}}"), "[comes:2 other_kept:1]"},
		"replacing":    {twins("{mode: ask, keep_source: [SRC]}"), "[comes:2 replaces:1]"},
		"some present": {placed, "[already_there:3 comes:1]"},
		"a taken name": {func(t *testing.T) *world {
			w := newWorld(t)
			w.write("curated/"+placedOne, "another file")
			return w
		}, "[comes:2 name_taken:1]"},
		"unverified": {func(t *testing.T) *world {
			w := placed(t)
			w.write("catchall/Videos/Solo/two.mp4", "changed since")
			return w
		}, "[already_there:2 comes:1 stays:1]"},
		"copy mode": {func(t *testing.T) *world {
			w := placed(t)
			w.set("mode: move\n", "mode: copy\n")
			return w
		}, "[comes:1]"},
		"photos": {func(t *testing.T) *world {
			w := newWorld(t)
			w.addPhotos()
			return w
		}, "[comes:3 photo_set:1]"},
		"excluded": {func(t *testing.T) *world {
			w := newWorld(t)
			w.set("mode: move\n", "mode: move\nexclude_files: ["+w.src.Scenes()[0].Files[0].Oshash+"]\n")
			return w
		}, "[comes:2]"},
		"held by another tool": {func(t *testing.T) *world {
			w := newWorld(t)
			w.set("mode: move\n", "mode: move\nignore: {paths: ["+w.dir+"/curated/videos/_held]}\n")
			w.addDestination("videos/_held/one.mp4", clip("Solo/one.mp4"), server.Scene{Title: "One"}, "", nil, nil)
			return w
		}, "[comes:2 held_there:1]"},
		"kept file missing": {twins("{mode: ask, keep_destination: {SRC: 0123456789abcdef}}"), "[comes:2 needs_decision:1]"},
		"a password in a title": {func(t *testing.T) *world {
			w := newWorld(t)
			w.set(`url: "http://source.test"`, `url: "http://source.test", username: u, password: Summer`)
			w.addSource("Solo/s.mp4", server.Scene{Title: "Summer", Date: "2023-01-01"}, w.solo)
			w.write("curated/videos/Net/Solo/2023/2023-01-01 - Ada - Summer.mp4", "other")
			return w
		}, "[comes:3 name_taken:1]"},
		"no room": {func(t *testing.T) *world {
			w := newWorld(t)
			w.dstH.full = 1000
			return w
		}, "[comes:3]"},
	} {
		t.Run(name, func(t *testing.T) {
			lab := newMCPLabIn(c.world(t), nil)
			before := lab.snapshot()
			p := lab.previewOf(margs{"performer": "Ada"})
			if lab.snapshot() != before {
				t.Error("it changed something")
			}
			var rep runReport
			if err := json.Unmarshal([]byte(lab.ok(words("run --performer Ada --json"))), &rep); err != nil {
				t.Fatal(err)
			}
			bring, quarantine, stay := 0, rep.Move.AfterCopy, 0
			for _, it := range rep.Items {
				if it.Conflict == "" {
					bring++
				}
			}
			for _, k := range rep.Move.Checks {
				if k.Verified() {
					quarantine++
				} else {
					stay++
				}
			}
			if p.Scenes != rep.Scenes || p.Bring != bring || p.Present != rep.Present || p.Quarantine != quarantine || p.Stay != stay ||
				p.Excluded != len(rep.Excluded) || p.Mode != rep.Move.Mode || p.Size != bytesize.Format(rep.Bytes+rep.Photos.Bytes()) || p.NoRoom != (len(rep.Errors) > 0) {
				t.Errorf("the preview says %+v, the run %+v and %+v", p, rep, rep.Move)
			}
			if p.what() != c.what {
				t.Errorf("%s, want %s", p.what(), c.what)
			}
		})
	}
}

func TestMCPPreviewRows(t *testing.T) {
	w, _, _ := newTwins(t)
	w.set("mode: move\n", "mode: move\nsame_scene: {mode: ask}\n")
	lab := newMCPLabIn(w, nil)
	entry := into[mcpList](lab, toolList, nil).Entries[0].ID
	p := lab.previewOf(margs{"entry": entry})
	first := p.Rows[0]
	if p.Entry != entry || first.What != comingAsk || first.Scene == "" || first.Size == "" || first.Why == "" ||
		first.From != path.Join(lab.dir, "catchall/Videos/Solo/one.mp4") || "videos/"+first.To != placedOne {
		t.Errorf("%+v", first)
	}

	lab.m.showNames = false
	for _, r := range lab.previewOf(margs{"entry": entry}).Rows {
		if r.Scene == "" || r.What == "" || r.Size == "" || r.From+r.To+r.Why != "" {
			t.Errorf("%+v", r)
		}
	}
	lab.code(codeInvalid, toolPreview, margs{"entry": entry, "performer": "Ada"})
	lab.code(codeInvalid, toolPreview, margs{"performer": "Ada", "commit": true})
	lab.code(codeNotFound, toolPreview, margs{"entry": "1-nothing"})
	lab.m.cfg.Quarantine.Dir = ""
	lab.code(codeConfig, toolPreview, margs{"entry": entry})
}

// A file the source's server still lists has no row, so its number is said.
func TestMCPPreviewCountsWhatIsGone(t *testing.T) {
	lab := newMCPLab(t, func(l *mcpLab, _ *mcpConfig) {
		if err := os.Remove(path.Join(l.dir, "catchall/Videos/Solo/one.mp4")); err != nil {
			t.Fatal(err)
		}
	})
	entry := into[mcpList](lab, toolList, nil).Entries[0].ID
	if p := lab.previewOf(margs{"entry": entry}); p.Gone != 1 || p.Scenes <= p.Bring+p.Present {
		t.Errorf("%+v", p)
	}
}

// One folder that does not answer ends the preview: the next would not either.
func TestMCPPreviewGivesUpOnADeadDisk(t *testing.T) {
	lab := newMCPLab(t, func(l *mcpLab, c *mcpConfig) { l.silent, c.quiet = true, 20*time.Millisecond })
	if msg := lab.code(codeHost, toolPreview, margs{"performer": "Ada"}); !strings.Contains(msg, "no answer in time") {
		t.Error(msg)
	}
	if n := lab.dirs.Load(); n > 8 {
		t.Errorf("%d folders asked for", n)
	}
}

// failing is a destination server that answers so many questions, then none.
type failing struct {
	server.Server
	good, asked int
}

func (f *failing) next() error {
	if f.asked++; f.asked > f.good {
		return errors.New("the server is gone")
	}
	return nil
}

func (f *failing) OshashPaths(ctx context.Context, h []string) (map[string][]string, error) {
	if err := f.next(); err != nil {
		return nil, err
	}
	return f.Server.OshashPaths(ctx, h)
}

func (f *failing) ScenesByOshash(ctx context.Context, h []string) (map[string]server.Scene, error) {
	if err := f.next(); err != nil {
		return nil, err
	}
	return f.Server.ScenesByOshash(ctx, h)
}

func TestMCPPreviewWithAServerGone(t *testing.T) {
	for good := range 2 {
		w, src, dst := newTwins(t)
		w.set("mode: move\n", "mode: move\nsame_scene: {mode: ask, keep_destination: {"+src+": "+dst+"}}\n")
		lab := newMCPLabIn(w, nil)
		gone := &failing{Server: w.dst, good: good}
		open := dialServer
		dialServer = func(ctx context.Context, name string, s config.Server, p config.Prompter) (server.Server, error) {
			if name == "destination" {
				return gone, nil
			}
			return open(ctx, name, s, p)
		}
		if msg := lab.code(codeServer, toolPreview, margs{"performer": "Ada"}); !strings.Contains(msg, "destination") {
			t.Error(msg)
		}
		if gone.asked != good+1 {
			t.Errorf("asked %d times", gone.asked)
		}
	}
}

func TestLookFSOnlyLooks(t *testing.T) {
	lab := newMCPLab(t, nil)
	fs, err := lab.m.onlyLook(context.Background(), lab.idleJob(), "source", lab.cfg.Source.SSH)
	if err != nil {
		t.Fatal(err)
	}
	ctx, p := context.Background(), path.Join(lab.dir, "catchall/new")
	_, ran := fs.Run(ctx, "true")
	for i, err := range []error{
		fs.MkdirAll(ctx, p), fs.Link(ctx, p, p), fs.Remove(ctx, p), fs.WriteFile(ctx, p, nil), ran,
		fs.Stream(ctx, strings.NewReader(""), nil, "true"),
	} {
		if !errors.Is(err, errOnlyLooks) {
			t.Errorf("%d: %v", i, err)
		}
	}
	if _, err := fs.Stat(ctx, p); !errors.Is(err, files.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
}

// downHost loses its connection at the first read inside a file.
type downHost struct {
	files.FS
	down *atomic.Bool
}

func (d downHost) ReadAt(context.Context, string, int64, int) ([]byte, error) {
	d.down.Store(true)
	return nil, ssh.ErrDown
}

func (d downHost) ReadDir(ctx context.Context, p string) ([]files.Info, error) {
	if d.down.Load() {
		return nil, ssh.ErrDown
	}
	return d.FS.ReadDir(ctx, p)
}

// Reading photo sets hides errors, but not a lost host.
func TestPreviewLosesAHostInAPhotoSet(t *testing.T) {
	w := newWorld(t)
	w.addPhotos()
	lab := newMCPLabIn(w, nil)
	open := dialFS
	dialFS = func(ctx context.Context, s config.SSH) (files.FS, error) {
		fs, err := open(ctx, s)
		if s.Host == "source.test" {
			return downHost{fs, &atomic.Bool{}}, err
		}
		return fs, err
	}
	lab.code(codeHost, toolPreview, margs{"performer": "Ada"})
}

func TestAskedServerCountsAfresh(t *testing.T) {
	lab := newMCPLab(t, nil)
	j := lab.idleJob()
	a := &askedServer{Server: lab.dst, j: j}
	for _, total := range []int{500, 20} {
		_, _ = asked(context.Background(), a, func(ctx context.Context) (int, error) {
			server.Step(ctx, 1, total)
			if total == 500 {
				server.Step(ctx, 500, total)
			}
			return 0, nil
		})
	}
	if v := j.View(); v.Done != 1 || v.Total != 20 {
		t.Error(line(v))
	}
}

func TestMCPWithoutPreview(t *testing.T) {
	lab := newMCPLab(t, func(_ *mcpLab, c *mcpConfig) { c.disable = []string{toolPreview} })
	j := into[mcpJob](lab, toolPlan, margs{"performer": "Ada"})
	if said := lab.s.InitializeResult().Instructions + j.Note; strings.Contains(said, toolPreview) || !strings.Contains(said, "apograph run") {
		t.Error(said)
	}
}

func (d downHost) FreeSpace(context.Context, string) (int64, error) { return 0, ssh.ErrDown }

// The free space is the last thing read, and may be missing; the host may not.
func TestPreviewLosesAHostAtTheEnd(t *testing.T) {
	lab := newMCPLab(t, func(_ *mcpLab, c *mcpConfig) { c.cfg.Mode = modeCopy })
	open := dialFS
	dialFS = func(ctx context.Context, s config.SSH) (files.FS, error) {
		fs, err := open(ctx, s)
		if s.Host == "destination.test" {
			return downHost{fs, &atomic.Bool{}}, err
		}
		return fs, err
	}
	lab.code(codeHost, toolPreview, margs{"performer": "Ada"})
}

// An error may quote a planned name, cut through a key.
func TestPlanFailedKeepsNoHalfKey(t *testing.T) {
	const key = "QzQz-zorblat-key-ZqZq"
	lab := newMCPLab(t, func(_ *mcpLab, c *mcpConfig) { c.cfg.Source.Server.APIKey = key })
	why := &coded{code: codeHost, say: "no", err: errors.New("cannot read /x/" + key[:9])}
	in := []plan.Input{{Scene: server.Scene{ID: "1", Title: "of " + key}}}
	if got := lab.m.explain(lab.m.planFailed(context.Background(), "it failed", why, in)); got.Code != codeHost || strings.Contains(got.Message, "Qz") {
		t.Errorf("%+v", got)
	}
	if got := lab.m.explain(lab.m.planFailed(context.Background(), "it failed", errors.New("two files"), nil)); got.Code != codeFailed || !strings.Contains(got.Message, "two files") {
		t.Errorf("%+v", got)
	}
}
