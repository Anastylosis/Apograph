package cove

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/servertest"
)

func options(a *servertest.Answers) Options {
	return Options{URL: "http://cove.test", APIToken: "token", HTTP: &http.Client{Transport: a}}
}

func answering(more ...servertest.Answer) *servertest.Answers {
	return &servertest.Answers{List: append(more,
		servertest.Answer{When: "GET /", Body: `{}`},
	)}
}

func TestUnauthorized(t *testing.T) {
	a := answering(servertest.Answer{When: "stats", Status: http.StatusUnauthorized})
	if _, err := Open(t.Context(), options(a)); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("%v", err)
	}
	a = answering(servertest.Answer{When: "stats", Status: http.StatusInternalServerError})
	if _, err := Open(t.Context(), options(a)); err == nil || errors.Is(err, ErrUnauthorized) {
		t.Errorf("a broken server: %v", err)
	}
}

// A Cove with sign-in off needs no credentials. One with sign-in on is not
// sent a request it would refuse.
func TestWithoutCredentials(t *testing.T) {
	open := func(a *servertest.Answers) error {
		o := options(a)
		o.APIToken = ""
		_, err := Open(t.Context(), o)
		return err
	}
	if err := open(answering(servertest.Answer{When: "system/status", Body: `{"authEnabled":false}`})); err != nil {
		t.Errorf("sign-in off: %v", err)
	}
	a := answering(servertest.Answer{When: "system/status", Body: `{"authEnabled":true}`})
	if err := open(a); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("sign-in on: %v", err)
	}
	if slices.ContainsFunc(a.Asked, func(r string) bool { return strings.Contains(r, "stats") }) {
		t.Errorf("asked for more than the status: %q", a.Asked)
	}
	err := open(answering(servertest.Answer{When: "stats", Status: http.StatusForbidden}))
	if !errors.Is(err, errUntrusted) || errors.Is(err, ErrUnauthorized) {
		t.Errorf("an address Cove does not trust: %v", err)
	}
}

func TestNeedsMigration(t *testing.T) {
	s, err := Open(t.Context(), options(answering(servertest.Answer{When: "status", Body: `{"version":"1.8.0","migrationRequired":true}`})))
	if err != nil {
		t.Fatal(err)
	}
	if info, err := s.Info(t.Context()); err != nil || info.Problem == "" {
		t.Errorf("%+v %v", info, err)
	}
}

// A cut run leaves no job behind on the server.
func TestCutCancelsTheJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := answering(
			servertest.Answer{When: "POST /api/metadata/scan", Body: `{"jobId":"7"}`},
			servertest.Answer{When: "GET /api/jobs", Body: `{"id":"7","status":"running"}`},
			servertest.Answer{When: "/api/jobs", Body: `{}`},
		)
		s, err := Open(t.Context(), options(a))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3500*time.Millisecond)
		defer cancel()
		if err := s.Scan(ctx, []string{"/media"}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%v, asked %q", err, a.Asked)
		}
		if got := a.Asked[len(a.Asked)-1]; got[:4] == "GET " {
			t.Errorf("the job was not cancelled: %q", a.Asked)
		}
	})
}

// Ids come from Cove as numbers; anything else is refused before a request.
func TestNotAnID(t *testing.T) {
	a := answering()
	s, err := Open(t.Context(), options(a))
	if err != nil {
		t.Fatal(err)
	}
	ctx, before := t.Context(), len(a.Asked)
	bad := "x"
	_, cover := s.Cover(ctx, bad)
	_, unmatch := s.Unmatch(ctx, bad)
	_, scene := s.SceneByID(ctx, bad)
	_, studio := s.EnsureStudio(ctx, "Solo", nil, bad)
	for name, err := range map[string]error{
		"cover": cover, "unmatch": unmatch, "scene": scene, "studio": studio,
		"absorb into": s.AbsorbScene(ctx, bad, "1", "1"), "absorb from": s.AbsorbScene(ctx, "1", bad, "1"), "absorb file": s.AbsorbScene(ctx, "1", "1", bad),
		"phash": s.SetPhash(ctx, bad, "ff"), "generate": s.Generate(ctx, []string{bad}),
		"identify": s.Identify(ctx, []string{bad}, server.IdentifyOptions{Sources: []string{"https://box.test"}}),
		"update":   s.UpdateScene(ctx, bad, server.SceneUpdate{}), "update studio": s.UpdateScene(ctx, "1", server.SceneUpdate{StudioID: &bad}),
		"update performers": s.UpdateScene(ctx, "1", server.SceneUpdate{PerformerIDs: []string{bad}}),
		"update tags":       s.UpdateScene(ctx, "1", server.SceneUpdate{TagIDs: []string{bad}}),
		"parent of":         s.SetStudioParent(ctx, bad, ""), "parent": s.SetStudioParent(ctx, "1", bad), "delete": s.DeleteStudio(ctx, bad),
	} {
		if err == nil {
			t.Errorf("%s took it", name)
		}
	}
	if len(a.Asked) != before {
		t.Errorf("asked %q", a.Asked[before:])
	}
}

func TestParallel(t *testing.T) {
	var most atomic.Int64
	ctx := server.WithSteps(t.Context(), func(done, total int) {
		if total != 20 {
			t.Errorf("of %d", total)
		}
		if int64(done) == 20 {
			most.Store(20)
		}
	})
	if err := parallel(ctx, 20, func(context.Context, int) error { return nil }); err != nil || most.Load() != 20 {
		t.Errorf("%v, %d done", err, most.Load())
	}
	err := parallel(t.Context(), 20, func(_ context.Context, i int) error {
		if i == 7 {
			panic("a surprise")
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "a surprise") {
		t.Errorf("%v", err)
	}
}

// A server that goes silent costs one timeout, not one for each video.
func TestParallelStopsAtTheFirstError(t *testing.T) {
	silent := errors.New("no answer")
	var asked, steps atomic.Int64
	ctx := server.WithSteps(t.Context(), func(int, int) { steps.Add(1) })
	err := parallel(ctx, 1000, func(ctx context.Context, i int) error {
		asked.Add(1)
		if i == 0 {
			return silent
		}
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, silent) || asked.Load() > detailWorkers || steps.Load() != 0 {
		t.Errorf("%v, %d asked, %d steps", err, asked.Load(), steps.Load())
	}
}

func TestSceneByID(t *testing.T) {
	a := answering(
		servertest.Answer{When: "GET /api/videos/7", Body: `{"id":7,"title":"One","performers":[{"id":1,"name":"Hester Prynne"}]}`},
		servertest.Answer{When: "GET /api/videos/8", Status: http.StatusNotFound},
		servertest.Answer{When: "/find", Body: `{"items":[],"totalCount":0}`},
	)
	s, err := Open(t.Context(), options(a))
	if err != nil {
		t.Fatal(err)
	}
	if sc, err := s.SceneByID(t.Context(), "7"); err != nil || sc.Title != "One" || len(sc.Performers) != 1 {
		t.Errorf("%+v %v, asked %q", sc, err, a.Asked)
	}
	if _, err := s.SceneByID(t.Context(), "8"); !errors.Is(err, server.ErrNotFound) {
		t.Errorf("%v", err)
	}
}
