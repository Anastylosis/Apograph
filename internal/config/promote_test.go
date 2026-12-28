package config

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const promoteTOML = `
stash_url = "https://big.example.test/graphql"
dest_root = "/mnt/tank/media/videos"
brands = ["Example Network", "Example: \"Two\" # <3"]
unidentified_dir = "_unknown"
undated_dir = "_nodate"
code_max_len = 12
max_performers = 4
exclude_genders = ["MALE"]
max_name_bytes = 170
stashdb_key_file = "~/.config/other/config.yaml"
duration_tolerance = 7
keep_duplicates = [
  "0123456789abcdef",  # kept
]
colour = "blue"

[promote]
small_stash_url = "https://small.example.test/graphql"
big_ssh = "media@big.example.test"
big_password_file = "~/.secret-big"
big_videos = "/share/Videos"
big_generated = "/share/generated"
big_copy_key = "/share/homes/media/.ssh/id_copy"
big_known_hosts = "/share/homes/media/.ssh/known_hosts"
big_work_dir = "/share/homes/media/.promote"
small_ssh = "media@small.example.test"
small_password_file = "~/.secret-small"
small_direct = "media@192.0.2.12"
staging = "/mnt/tank/media/incoming"
small_media_root = "/mnt/tank/media"
small_container_root = "/media"
small_generated = "/mnt/apps/generated"
performer_root = "people"

[brand_studios]
"Example Network" = ["Example Studio"]
`

func TestFromPromote(t *testing.T) {
	out, notes, err := FromPromote([]byte(promoteTOML))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	want := Default()
	want.expand()
	s, d, l := &want.Source, &want.Destination, &want.Layout
	s.Server.URL, d.Server.URL = "https://big.example.test", "https://small.example.test"
	s.SSH.Host, s.SSH.User = "big.example.test", "media"
	d.SSH.Host, d.SSH.User, d.SSH.Direct = "small.example.test", "media", "192.0.2.12"
	s.Paths, d.Paths = map[string]string{"/data": "/share/Videos"}, map[string]string{"/media": "/mnt/tank/media"}
	s.Generated, d.Generated, d.Staging = "/share/generated", "/mnt/apps/generated", "/mnt/tank/media/incoming"
	l.DestRoot, l.Brands = "/mnt/tank/media/videos", []string{"Example Network", `Example: "Two" # <3`}
	l.BrandStudios = map[string][]string{"Example Network": {"Example Studio"}}
	l.UnidentifiedDir, l.Undated = "_unknown", "{studio_path}/_nodate/<{performers} - >{title}"
	l.CodeMaxLen, l.MaxPerformers, l.MaxNameBytes, l.DurationTolerance = 12, 4, 170, 7
	l.KeepDuplicates, l.DuplicatesBox = []string{"0123456789abcdef"}, promoteBox
	want.Identify.StashBoxes = []StashBox{{Endpoint: promoteBox}}
	want.Copy.Key = "/share/homes/media/.ssh/id_copy"
	want.Extras.Links, want.Extras.Flatten = "/mnt/tank/media/people", true
	want.Extras.Photos = Photos{From: []string{"/share/Videos"}, Dir: "/mnt/tank/media/photos"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if a, b := bytes.Count(out, []byte("#")), bytes.Count(defaultYAML, []byte("#")); a != b+1 { // one in a brand
		t.Errorf("%d comments, the default has %d", a, b)
	}
	if !slices.Contains(notes, "not carried over: colour") || strings.Contains(strings.Join(notes, "\n"), "not carried over: promote") {
		t.Errorf("%q", notes)
	}
	if strings.Contains(strings.Join(notes, "\n")+string(out), "secret") {
		t.Error("a password file's path was carried over")
	}

	// organize.py alone needs no [promote].
	out, _, err = FromPromote([]byte("dest_root = \"/srv/videos\"\n"))
	if err != nil || !strings.Contains(string(out), `dest_root: "/srv/videos"`) {
		t.Errorf("%v", err)
	}
	for name, bad := range map[string]string{
		"not toml":        "a: b",
		"something else":  "a = 1",
		"unnamed hosts":   "[promote]\nstaging = \"/x\"",
		"two curated":     "[promote]\na_stash_url = \"x\"\nb_stash_url = \"y\"\nc_videos = \"/z\"",
		"wrong type":      "dest_root = \"/x\"\nbrands = 3",
		"not a good path": "[promote]\na_stash_url = \"x\"\nb_videos = \"Videos\"",
	} {
		if _, _, err := FromPromote([]byte(bad)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestFill(t *testing.T) {
	if _, err := Fill(map[string]any{"source.nope": 1}); err == nil {
		t.Error("filled a setting that does not exist")
	}
	out, err := Fill(nil)
	if err != nil || !bytes.Equal(out, defaultYAML) {
		t.Errorf("nothing to fill, but it changed: %v", err)
	}
}
