package plan

import "testing"

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"Therapy: A Story":          "Therapy - A Story",
		"a/b\\c":                    "a-b-c",
		`say "hi"`:                  "say 'hi'",
		"what? <now> | *":           "what now",
		"  lots \t of\u00a0space  ": "lots of space",
		"ends with dots...":         "ends with dots",
		"CON":                       "_CON",
		"nul.txt":                   "_nul.txt",
		"COM1 thing":                "COM1 thing",
		"e\u0301":                   "é",
		"x :y":                      "x - y",
		"":                          "",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestKey(t *testing.T) {
	if Key("Émilie-O'Brien") != Key("emilie obrien") || Key("Straße") != Key("STRASSE") {
		t.Fatal("key")
	}
	if Key("!!!") != "" {
		t.Fatal("punctuation kept")
	}
}

func TestTrimBytes(t *testing.T) {
	if got := trimBytes("ab ćd", 4); got != "ab" {
		t.Fatalf("%q", got)
	}
	if got := trimBytes("abc", 3); got != "abc" {
		t.Fatalf("%q", got)
	}
	if got := trimBytes("abc", -2); got != "" {
		t.Fatalf("%q", got)
	}
}

func TestPythonPaths(t *testing.T) {
	for in, want := range map[string][2]string{
		"a.mp4": {"a", ".mp4"}, ".hidden": {".hidden", ""}, "..x": {"..x", ""}, "a.b.c": {"a.b", ".c"}, "noext": {"noext", ""},
	} {
		if s, e := splitExt(in); s != want[0] || e != want[1] {
			t.Errorf("splitExt(%q) = %q %q", in, s, e)
		}
	}
	if dirname("/a/b/c.mp4") != "/a/b" || dirname("c.mp4") != "" || dirname("/c") != "/" {
		t.Fatal("dirname")
	}
	if join("/root", "", "x") != "/root/x" || join("/root", "a", "b.mp4") != "/root/a/b.mp4" {
		t.Fatal("join")
	}
}

func TestGoodCode(t *testing.T) {
	for code, want := range map[string]bool{"77200": true, "ABC-123": true, "i-did-this-for-you": false, "": false, "12345678901234567": false, "a b1": false} {
		if goodCode(code, 16) != want {
			t.Errorf("goodCode(%q)", code)
		}
	}
}
