package config

import (
	"fmt"
	"net"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// promote.py knew one stash-box and one name for the source's library.
const (
	promoteBox  = "https://stashdb.org/graphql"
	promoteData = "/data"
)

// FromPromote makes a config file of promote.py's config.toml. notes say
// what is left to do by hand.
//
// Its [promote] keys start with the names its owner gave the two hosts:
// <curated>_stash_url and <catch-all>_videos tell which is which.
func FromPromote(data []byte) (out []byte, notes []string, err error) {
	var old map[string]any
	if err := toml.Unmarshal(data, &old); err != nil {
		return nil, nil, err
	}
	promote, _ := old["promote"].(map[string]any)
	delete(old, "promote")
	if promote == nil && old["dest_root"] == nil {
		return nil, nil, fmt.Errorf("not promote.py's config: it has neither dest_root nor [promote]")
	}
	m := &migration{set: map[string]any{}}

	m.text(old, "stash_url", func(v string) { m.set["source.server.url"] = strings.TrimSuffix(v, "/graphql") })
	for _, k := range []string{"dest_root", "brands", "brand_studios", "unidentified_dir", "max_performers", "exclude_genders",
		"code_max_len", "max_name_bytes", "duration_tolerance", "keep_duplicates"} {
		if v, ok := old[k]; ok {
			m.set["layout."+k] = v
			delete(old, k)
		}
	}
	m.text(old, "undated_dir", func(v string) {
		m.set["layout.undated"] = strings.Replace(Default().Layout.Undated, "_undated", v, 1)
	})
	m.text(old, "stashdb_key_file", func(string) {
		m.set["layout.duplicates_box"] = promoteBox
		m.set["identify.stash_boxes"] = []map[string]string{{"endpoint": promoteBox, "api_key": ""}}
		m.note("identify.stash_boxes: give the box's api_key, or empty layout.duplicates_box")
	})

	if promote != nil {
		if err := m.hosts(promote); err != nil {
			return nil, nil, err
		}
	}
	for _, k := range leftOver(old, promote) {
		m.note("not carried over: " + k)
	}
	m.note("both servers: set an api_key, or be asked for it")
	m.note("quarantine.dir: set it, or set mode to copy, which is what promote.py did")
	out, err = Fill(m.set)
	return out, m.notes, err
}

type migration struct {
	set   map[string]any
	notes []string
}

func (m *migration) note(s string) { m.notes = append(m.notes, s) }

// text takes a string setting out of from, if it is there and not empty.
func (m *migration) text(from map[string]any, key string, use func(string)) {
	v, ok := from[key].(string)
	if !ok {
		return
	}
	delete(from, key)
	if v != "" {
		use(v)
	}
}

func (m *migration) hosts(from map[string]any) error {
	curated, err := prefix(from, "_stash_url")
	if err != nil {
		return err
	}
	catchAll, err := prefix(from, "_videos")
	if err != nil {
		return err
	}
	to := func(setting string) func(string) { return func(v string) { m.set[setting] = v } }

	m.text(from, curated+"_stash_url", func(v string) { m.set["destination.server.url"] = strings.TrimSuffix(v, "/graphql") })
	for _, s := range []struct{ side, name string }{{"source", catchAll}, {"destination", curated}} {
		m.text(from, s.name+"_ssh", func(v string) {
			user, host := login(v)
			m.set[s.side+".ssh.host"], m.set[s.side+".ssh.user"] = host, user
		})
		m.text(from, s.name+"_generated", to(s.side+".generated"))
		m.text(from, s.name+"_password_file", func(string) {
			m.note(s.side + ".ssh: Apograph logs in with a key, not a password; run ssh-copy-id for this host")
		})
	}
	m.text(from, curated+"_direct", func(v string) { _, m.set["destination.ssh.direct"] = login(v) })
	m.text(from, catchAll+"_copy_key", to("copy.key"))
	m.text(from, "staging", to("destination.staging"))
	// Apograph needs neither: it streams its scripts, and ssh on the source
	// host has a known_hosts of its own.
	delete(from, catchAll+"_work_dir")
	m.text(from, catchAll+"_known_hosts", func(string) {
		m.note("the source host must know the destination's host key: log in once by hand from there")
	})

	m.text(from, catchAll+"_videos", func(v string) {
		m.set["source.paths"] = map[string]string{promoteData: v}
		m.set["extras.photos.from"] = []string{v}
	})
	performers := "performers"
	m.text(from, "performer_root", func(v string) { performers = v })
	m.text(from, curated+"_media_root", func(root string) {
		seen := root
		m.text(from, curated+"_container_root", func(v string) { seen = v })
		m.set["destination.paths"] = map[string]string{seen: root}
		m.set["extras.links"] = path.Join(root, performers)
		m.set["extras.photos.dir"] = path.Join(root, "photos")
	})
	if m.set["extras.photos.from"] == nil || m.set["extras.photos.dir"] == nil {
		delete(m.set, "extras.photos.from")
		delete(m.set, "extras.photos.dir")
	}
	// promote.py always did this.
	m.set["extras.flatten"] = true
	m.note("extras.flatten is on, as in promote.py: on the whole destination server only brands stay parent studios")
	return nil
}

// prefix is what stands before suffix in the one key that ends with it.
func prefix(from map[string]any, suffix string) (string, error) {
	var found []string
	for k := range from {
		if p, ok := strings.CutSuffix(k, suffix); ok && p != "" {
			found = append(found, p)
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("[promote] needs one key ending in %s, to tell its two hosts apart; it has %d", suffix, len(found))
	}
	return found[0], nil
}

// login splits user@host.
func login(v string) (user, host string) {
	user, host, ok := strings.Cut(v, "@")
	if !ok {
		user, host = "", v
	}
	// An address that needs brackets only beside a port.
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		host = ip.String()
	}
	return user, host
}

func leftOver(old, promote map[string]any) []string {
	var out []string
	for k := range old {
		out = append(out, k)
	}
	for k := range promote {
		out = append(out, "promote."+k)
	}
	sort.Strings(out)
	return slices.Compact(out)
}
