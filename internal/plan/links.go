package plan

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/server"
)

// Links plans the performer view under root: for every scene whose first
// file is in the library (not in an unidentified folder) and that has a
// title, a date and a studio, one hard link per performer whose gender is
// not excluded:
//
//	<root>/<performer>/<studio>/<date> - <title>[ [code]].<ext>
//
// It maps each link's host path to the host path of the file it links to.
func Links(r Rules, paths *pathmap.Map, root string, scenes []server.Scene) map[string]string {
	lib := strings.TrimSuffix(r.DestRoot, "/") + "/"
	type candidate struct {
		sc   server.Scene
		file string
	}
	var cs []candidate
	for _, sc := range scenes {
		if len(sc.Files) == 0 || sc.Title == "" || sc.Date == "" || sc.Studio == nil {
			continue
		}
		host := paths.ToHost(sc.Files[0].Path)
		if !strings.HasPrefix(host, lib) || strings.Contains(host, "/"+r.UnidentifiedDir+"/") {
			continue
		}
		cs = append(cs, candidate{sc, host})
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].file < cs[j].file })

	excluded := map[string]bool{}
	for _, g := range r.ExcludeGenders {
		excluded[server.NormalizeGender(g)] = true
	}
	want := map[string]string{}
	seen := map[string]int{}
	for _, c := range cs {
		sc := c.sc
		_, ext := splitExt(path.Base(c.file))
		base := sc.Date + " - " + Clean(sc.Title)
		if goodCode(sc.Code, r.CodeMaxLen) {
			base += " [" + sc.Code + "]"
		}
		base = trimBytes(base, r.MaxNameBytes-8)
		studio := Clean(sc.Studio.Name)
		for _, p := range sc.Performers {
			name := Clean(p.Name)
			if excluded[server.NormalizeGender(p.Gender)] || name == "" || studio == "" {
				continue
			}
			folder := path.Join(root, name, studio)
			k := Fold(path.Join(folder, base))
			seen[k]++
			n := base
			if seen[k] > 1 {
				n += fmt.Sprintf(" (%d)", seen[k])
			}
			want[path.Join(folder, n+strings.ToLower(ext))] = c.file
		}
	}
	return want
}
