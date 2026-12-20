package plan

import (
	"reflect"
	"strings"
	"testing"
)

func TestTemplateRender(t *testing.T) {
	tpl, err := ParseTemplate("{studio_path}/{year}/{date} - <{performers} - >{title}")
	if err != nil {
		t.Fatal(err)
	}
	v := map[string]string{"studio_path": "Brand/Sub", "year": "2020", "date": "2020-01-02", "title": "T"}
	folders, name := tpl.Render(v)
	if !reflect.DeepEqual(folders, []string{"Brand", "Sub", "2020"}) || name != "2020-01-02 - T" {
		t.Fatalf("%v %q", folders, name)
	}
	v["performers"] = "A, B +1"
	if _, name = tpl.Render(v); name != "2020-01-02 - A, B +1 - T" {
		t.Fatal(name)
	}
	if !tpl.Uses("title") || tpl.Uses("code") {
		t.Fatal("Uses")
	}
}

func TestTemplateEmptyFolderDropped(t *testing.T) {
	tpl, _ := ParseTemplate("{brand}/{studio}/{title}")
	folders, _ := tpl.Render(map[string]string{"studio": "S", "title": "T"})
	if !reflect.DeepEqual(folders, []string{"S"}) {
		t.Fatal(folders)
	}
}

func TestTemplateErrors(t *testing.T) {
	for src, want := range map[string]string{
		"":                 "empty",
		"{studio}/{nope}":  "unknown token",
		"{studio}/{title":  "unclosed {",
		"{studio}/<{title": "unclosed <",
		"{studio}/a>b":     "unmatched",
		"{studio}/fixed":   "at least one",
		"{studio}/<x>":     "no {token}",
		"{studio}/<<{x}>>": "nest",
		"{title}: x":       "not allowed",
	} {
		if _, err := ParseTemplate(src); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", src, err, want)
		}
	}
}
