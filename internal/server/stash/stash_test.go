package stash

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/servertest"
)

var ready = []servertest.Answer{
	{When: "systemStatus", Body: `{"data":{"systemStatus":{"status":"OK"}}}`},
	{When: "findScenes", Body: `{"data":{"findScenes":{"count":0,"scenes":[]}}}`},
}

func answering(more ...servertest.Answer) *servertest.Answers {
	return &servertest.Answers{List: append(more, ready...)}
}

func connect(t *testing.T, a *servertest.Answers) *Server {
	t.Helper()
	s, err := Open(t.Context(), Options{URL: "http://stash.test", HTTP: &http.Client{Transport: a}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLogin(t *testing.T) {
	try := func(a *servertest.Answers) error {
		_, err := Open(t.Context(), Options{URL: "http://stash.test/graphql", Username: "u", Password: "p", HTTP: &http.Client{Transport: a}})
		return err
	}
	good := answering(servertest.Answer{When: "POST /login", Status: http.StatusFound, Cookie: "session=abc"})
	if err := try(good); err != nil || good.Count("POST /login") != 1 {
		t.Errorf("login: %v, asked %q", err, good.Asked)
	}
	if err := try(answering(servertest.Answer{When: "POST /login", Status: http.StatusUnauthorized})); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("a refused login: %v", err)
	}
}

func TestUnauthorized(t *testing.T) {
	for name, a := range map[string]servertest.Answer{
		"status":  {When: "findScenes", Status: http.StatusUnauthorized},
		"message": {When: "findScenes", Body: `{"errors":[{"message":"Unauthorized"}]}`},
	} {
		if _, err := Open(t.Context(), Options{URL: "http://stash.test", HTTP: &http.Client{Transport: answering(a)}}); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Open(t.Context(), Options{URL: "http://stash.test", HTTP: &http.Client{Transport: answering(
		servertest.Answer{When: "findScenes", Status: http.StatusInternalServerError})}}); err == nil || errors.Is(err, ErrUnauthorized) {
		t.Errorf("a broken server: %v", err)
	}
}

func TestInfoProblem(t *testing.T) {
	a := &servertest.Answers{List: []servertest.Answer{
		{When: "systemStatus", Body: `{"data":{"systemStatus":{"status":"NEEDS_MIGRATION"}}}`},
		{When: "findScenes", Body: ready[1].Body},
		{When: "version", Body: `{"data":{"version":{"version":"","hash":"abc"}}}`},
	}}
	if info, err := connect(t, a).Info(t.Context()); err != nil || info.Problem != "status NEEDS_MIGRATION" || info.Version != "build abc" {
		t.Errorf("%+v %v", info, err)
	}
}

func scanning(job string) *servertest.Answers {
	return answering(
		servertest.Answer{When: "metadataScan", Body: `{"data":{"metadataScan":"7"}}`},
		servertest.Answer{When: "stopJob", Body: `{"data":{"stopJob":true}}`},
		servertest.Answer{When: "findJob", Body: `{"data":{"findJob":` + job + `}}`},
	)
}

func TestJobsThatDoNotFinish(t *testing.T) {
	for job, want := range map[string]string{
		`null`: "left the queue",
		`{"id":"7","status":"FAILED","description":"Scanning","error":"disk gone"}`: "disk gone",
		`{"id":"7","status":"CANCELLED","description":"Scanning"}`:                  "CANCELLED",
	} {
		if err := connect(t, scanning(job)).Scan(t.Context(), []string{"/media"}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", job, err)
		}
	}
}

// A cut run leaves no job behind on the server.
func TestCutStopsTheJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := scanning(`{"id":"7","status":"RUNNING","description":"Scanning"}`)
		s := connect(t, a)
		ctx, cancel := context.WithTimeout(t.Context(), 3500*time.Millisecond)
		defer cancel()
		if err := s.Scan(ctx, []string{"/media"}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if a.Count("findJob") < 3 || a.Count("stopJob") != 1 {
			t.Errorf("asked %q", a.Asked)
		}
	})
}

func TestStepsOfALongRead(t *testing.T) {
	page := func(n string) servertest.Answer {
		return servertest.Answer{When: `"page":` + n, Body: `{"data":{"findScenes":{"count":2,"scenes":[{"id":"` + n + `"}]}}}`}
	}
	s := connect(t, answering(page("2"), servertest.Answer{When: "performers { id", Body: page("1").Body}))
	var got []int
	ctx := server.WithSteps(t.Context(), func(done, total int) { got = append(got, done, total) })
	if _, err := s.scenes(ctx, nil); err != nil || len(got) == 0 || got[len(got)-1] != 2 || got[len(got)-2] != 2 {
		t.Errorf("%v, %v", got, err)
	}
}

func TestSceneByID(t *testing.T) {
	a := answering(
		servertest.Answer{When: `"id":"7"`, Body: `{"data":{"findScene":{"id":"7","title":"One","performers":[{"id":"1","name":"Hester Prynne"}]}}}`},
		servertest.Answer{When: "findScene(", Body: `{"data":{"findScene":null}}`},
	)
	s := connect(t, a)
	if sc, err := s.SceneByID(t.Context(), "7"); err != nil || sc.Title != "One" || len(sc.Performers) != 1 {
		t.Errorf("%+v %v, asked %q", sc, err, a.Asked)
	}
	if _, err := s.SceneByID(t.Context(), "8"); !errors.Is(err, server.ErrNotFound) {
		t.Errorf("%v", err)
	}
}
