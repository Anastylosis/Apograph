// Package plan decides where each file goes: its folder and name in the
// curated library, from the scene's metadata and the naming rules. It reads
// no files and changes nothing; the result is a list of rows that can be
// written as TSV and carried out later.
package plan

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/server"
)

// Rules are the naming rules, from the config's layout section.
type Rules struct {
	DestRoot        string
	Dated           *Template
	Undated         *Template
	UnidentifiedDir string
	Brands          []string
	// BrandStudios are sub-studios a brand claims whatever the server says.
	BrandStudios      map[string][]string
	MaxPerformers     int
	ExcludeGenders    []string
	CodeMaxLen        int
	MaxNameBytes      int
	DurationTolerance float64
	KeepDuplicates    []string
	// DuplicateBox is the stash-box whose scene ids mark copies of one scene;
	// empty turns the duplicate check off.
	DuplicateBox string
}

// Input is one scene to plan, with the folder its files go to when it has
// no studio.
type Input struct {
	Scene    server.Scene
	Fallback string
}

// Durations looks scenes up on a stash-box and returns each one's duration
// in seconds; unknown ids are left out.
type Durations func(ctx context.Context, endpoint string, ids []string) (map[string]int, error)

// Row is one file's move.
type Row struct {
	SceneID string `json:"scene_id"`
	// ServerPath is the file as the source server reports it; Src and Dst
	// are host paths.
	ServerPath string   `json:"server_path"`
	Src        string   `json:"source"`
	Dst        string   `json:"destination"`
	Notes      []string `json:"notes,omitempty"`
	Size       int64    `json:"size"`
	Oshash     string   `json:"oshash"`
	StashID    string   `json:"stash_id,omitempty"`
}

// Moves reports whether the row changes anything.
func (r Row) Moves() bool { return r.Src != r.Dst }

type Plan struct {
	Rows []Row
}

// ErrDuplicates means two files would land on one name.
var ErrDuplicates = errors.New("plan: several files would get the same name")

type row struct {
	id, spath, src string
	height         int
	size           int64
	dur            float64
	oshash, sdb    string
	top            []string
	parts          []string
	base, ext      string
	suffix         []string
	code           string
	num            int
	notes          []string
}

func (r *row) unidentified() bool {
	return slices.ContainsFunc(r.notes, func(n string) bool { return strings.HasPrefix(n, "unidentified") })
}

type planner struct {
	rules  Rules
	paths  *pathmap.Map
	brands map[string]string
	// brandOf is a sub-studio's key -> its brand, from BrandStudios.
	brandOf map[string]string
}

// Make plans every file of every scene. paths maps the server's paths to
// the host's; a file it does not cover is an error.
func Make(ctx context.Context, rules Rules, paths *pathmap.Map, inputs []Input, durations Durations) (*Plan, error) {
	p := &planner{rules: rules, paths: paths, brands: map[string]string{}, brandOf: map[string]string{}}
	for _, b := range rules.Brands {
		p.brands[Key(b)] = b
	}
	brandNames := make([]string, 0, len(rules.BrandStudios))
	for b := range rules.BrandStudios {
		brandNames = append(brandNames, b)
	}
	sort.Strings(brandNames)
	for _, b := range brandNames {
		for _, s := range rules.BrandStudios[b] {
			if _, taken := p.brandOf[Key(s)]; !taken {
				p.brandOf[Key(s)] = b
			}
		}
	}

	var rows []*row
	for _, in := range inputs {
		rs, err := p.scene(in)
		if err != nil {
			return nil, err
		}
		rows = append(rows, rs...)
	}
	if err := p.duplicates(ctx, rows, durations); err != nil {
		return nil, err
	}
	p.leaveUnidentifiedInPlace(rows)
	canonicalFolders(rows)
	if err := p.collisions(rows); err != nil {
		return nil, err
	}

	slices.SortFunc(rows, func(a, b *row) int { return strings.Compare(p.dst(a), p.dst(b)) })
	out := &Plan{Rows: make([]Row, len(rows))}
	for i, r := range rows {
		out.Rows[i] = Row{
			SceneID: r.id, ServerPath: r.spath, Src: r.src, Dst: p.dst(r),
			Notes: r.notes, Size: r.size, Oshash: r.oshash, StashID: r.sdb,
		}
	}
	return out, nil
}

func chain(st *server.Studio) []string {
	var out []string
	for ; st != nil; st = st.Parent {
		out = append(out, st.Name)
	}
	return out
}

// topFolders is [Studio], [Brand] or [Brand, Studio]: a studio nests under
// a brand that claims it, or that is in its parent chain.
func (p *planner) topFolders(st *server.Studio) []string {
	c := chain(st)
	if b, ok := p.brandOf[Key(c[0])]; ok {
		return []string{Clean(b), Clean(c[0])}
	}
	for _, name := range c {
		if _, ok := p.brands[Key(name)]; ok {
			if Key(name) == Key(c[0]) {
				return []string{Clean(name)}
			}
			return []string{Clean(name), Clean(c[0])}
		}
	}
	return []string{Clean(c[0])}
}

func genderRank(g string) int {
	switch g {
	case "FEMALE", "TRANSGENDER_FEMALE":
		return 0
	case "MALE":
		return 2
	}
	return 1
}

// performers lists who is named: women first, then others, then men,
// alphabetical within each; never an excluded gender, and never a
// performer the studio is named after.
func (p *planner) performers(sc server.Scene) string {
	var studios []string
	for _, n := range chain(sc.Studio) {
		studios = append(studios, Fold(n))
	}
	isStudio := func(name string) bool {
		n := strings.TrimFunc(Fold(name), isSpace)
		for _, c := range studios {
			if Key(n) == Key(c) || strings.HasPrefix(c, n+" ") {
				return true
			}
		}
		return false
	}
	var ps []server.Performer
	for _, pf := range sc.Performers {
		if Key(pf.Name) != "" && !isStudio(pf.Name) && !slices.Contains(p.rules.ExcludeGenders, pf.Gender) {
			ps = append(ps, pf)
		}
	}
	slices.SortStableFunc(ps, func(a, b server.Performer) int {
		return cmp.Or(cmp.Compare(genderRank(a.Gender), genderRank(b.Gender)), strings.Compare(Fold(a.Name), Fold(b.Name)))
	})
	var names []string
	for _, pf := range ps {
		if n := Clean(pf.Name); n != "" {
			names = append(names, n)
		}
	}
	n := p.rules.MaxPerformers
	if len(names) <= n {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s +%d", strings.Join(names[:n], ", "), len(names)-n)
}

// sourceDirs is the file's folders under its library root, kept inside
// _unidentified so its origin stays visible. A first folder named like the
// top folder adds nothing and is dropped.
func (p *planner) sourceDirs(spath string, top []string) []string {
	prefix, _, ok := p.paths.Resolve(spath)
	var rel string
	if ok {
		rel = dirname(strings.TrimPrefix(spath, prefix))
	}
	var parts []string
	for _, d := range strings.Split(rel, "/") {
		if d != "" && Clean(d) != "" {
			parts = append(parts, Clean(d))
		}
	}
	if len(parts) > 0 && len(top) > 0 && Key(parts[0]) == Key(top[0]) {
		parts = parts[1:]
	}
	return parts
}

func (p *planner) toUnidentified(r *row, top []string, why string) {
	stem, ext := splitExt(basename(r.spath))
	r.parts = append(append(slices.Clone(top), p.rules.UnidentifiedDir), p.sourceDirs(r.spath, top)...)
	r.base = Clean(stem)
	if r.base == "" {
		r.base = "_"
	}
	r.ext, r.suffix, r.code, r.notes = ext, nil, "", []string{why}
}

// validDate is YYYY-MM-DD, digits as Python's \d reads them.
func validDate(d string) bool {
	rs := []rune(d)
	if len(rs) != 10 || rs[4] != '-' || rs[7] != '-' {
		return false
	}
	return isDigits(string(rs[:4])) && isDigits(string(rs[5:7])) && isDigits(string(rs[8:]))
}

func (p *planner) scene(in Input) ([]*row, error) {
	sc := in.Scene
	title := Clean(sc.Title)
	date := sc.Date
	if !validDate(date) {
		date = ""
	}
	studio := sc.Studio
	if studio != nil && Clean(studio.Name) == "" {
		studio = nil
	}
	var sdb string
	for _, s := range sc.StashIDs {
		if s.Endpoint == p.rules.DuplicateBox && p.rules.DuplicateBox != "" {
			sdb = s.ID
			break
		}
	}
	top := []string{Clean(in.Fallback)}
	if studio != nil {
		top = p.topFolders(studio)
	}

	var out []*row
	for n, f := range sc.Files {
		_, host, ok := p.paths.Resolve(f.Path)
		if !ok {
			return nil, fmt.Errorf("plan: %s is outside every path mapping", f.Path)
		}
		r := &row{
			id: sc.ID, spath: f.Path, src: host, height: f.Height, size: f.Size, dur: f.Duration,
			oshash: f.Oshash, sdb: sdb, top: top,
		}
		out = append(out, r)
		if studio == nil || title == "" {
			var missing []string
			if studio == nil {
				missing = append(missing, "studio")
			}
			if title == "" {
				missing = append(missing, "title")
			}
			p.toUnidentified(r, top, "unidentified:no-"+strings.Join(missing, "/"))
			continue
		}
		code := ""
		if goodCode(sc.Code, p.rules.CodeMaxLen) {
			code = sc.Code
		}
		v := map[string]string{
			"studio_path": strings.Join(top, "/"),
			"studio":      Clean(studio.Name),
			"performers":  p.performers(sc),
			"title":       title,
			"code":        code,
		}
		if _, isBrand := p.brands[Key(studio.Name)]; len(top) == 2 || isBrand {
			v["brand"] = top[0]
		}
		if studio.Parent != nil {
			v["parent"] = Clean(studio.Parent.Name)
		}
		tpl := p.rules.Undated
		if date != "" {
			rs := []rune(date)
			v["date"], v["year"], v["month"], v["day"] = date, string(rs[:4]), string(rs[5:7]), string(rs[8:])
			tpl = p.rules.Dated
		}
		r.parts, r.base = tpl.Render(v)
		if date == "" {
			r.notes = append(r.notes, "undated")
		}
		_, ext := splitExt(basename(f.Path))
		r.ext = strings.ToLower(ext)
		if n > 0 {
			r.suffix = append(r.suffix, fmt.Sprintf(" (file %d)", n+1))
		}
		if code != "" {
			r.notes = append(r.notes, "code")
			if !tpl.Uses("code") {
				r.code = code
			}
		}
	}
	return out, nil
}

// duplicates sends to _unidentified the copies of one stash-box scene whose
// duration is off the box's, provided another copy matches it.
func (p *planner) duplicates(ctx context.Context, rows []*row, durations Durations) error {
	if durations == nil || p.rules.DuplicateBox == "" {
		return nil
	}
	var order []string
	by := map[string][]*row{}
	for _, r := range rows {
		if r.sdb == "" || r.unidentified() {
			continue
		}
		if _, ok := by[r.sdb]; !ok {
			order = append(order, r.sdb)
		}
		by[r.sdb] = append(by[r.sdb], r)
	}
	var ids []string
	for _, id := range order {
		scenes := map[string]bool{}
		for _, r := range by[id] {
			scenes[r.id] = true
		}
		if len(scenes) > 1 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	durs, err := durations(ctx, p.rules.DuplicateBox, ids)
	if err != nil {
		return fmt.Errorf("plan: stash-box durations: %w", err)
	}
	for _, id := range ids {
		sdur := durs[id]
		if sdur == 0 {
			continue
		}
		grp := by[id]
		var ok []*row
		for _, r := range grp {
			if (r.dur != 0 && math.Abs(r.dur-float64(sdur)) <= p.rules.DurationTolerance) || slices.Contains(p.rules.KeepDuplicates, r.oshash) {
				ok = append(ok, r)
			}
		}
		if len(ok) == 0 {
			continue
		}
		for _, r := range grp {
			if !slices.Contains(ok, r) {
				p.toUnidentified(r, r.top, fmt.Sprintf("unidentified:dup-duration(%.0fs vs StashDB %ds)", r.dur, sdur))
			}
		}
	}
	return nil
}

// leaveUnidentifiedInPlace keeps an unidentified file already in the
// library where it is, so a replan never nests _unidentified in itself.
func (p *planner) leaveUnidentifiedInPlace(rows []*row) {
	root := strings.TrimRight(p.rules.DestRoot, "/") + "/"
	for _, r := range rows {
		if !r.unidentified() || !strings.HasPrefix(r.src, root) {
			continue
		}
		rel := r.src[len(root):]
		r.parts = strings.Split(dirname(rel), "/")
		r.base, r.ext = splitExt(basename(rel))
		r.suffix, r.code, r.num = nil, "", 0
	}
}

func idLess(a, b string) int {
	ai, aerr := strconv.Atoi(a)
	bi, berr := strconv.Atoi(b)
	if aerr == nil && berr == nil {
		return cmp.Compare(ai, bi)
	}
	return strings.Compare(a, b)
}

// canonicalFolders gives each folder one spelling, whatever its case: the
// first scene's, by id.
func canonicalFolders(rows []*row) {
	sorted := slices.Clone(rows)
	slices.SortStableFunc(sorted, func(a, b *row) int { return cmp.Or(idLess(a.id, b.id), strings.Compare(a.src, b.src)) })
	canon := map[string]string{}
	for _, r := range sorted {
		var out []string
		for _, part := range r.parts {
			k := Fold(strings.Join(append(slices.Clone(out), part), "/"))
			if c, ok := canon[k]; ok {
				part = c
			} else {
				canon[k] = part
			}
			out = append(out, part)
		}
		r.parts = out
	}
}

// name puts the trimmed base before the suffixes that make it unique, which
// are never cut.
func (p *planner) name(r *row, num int) string {
	tail := strings.Join(r.suffix, "")
	if r.code != "" {
		tail += " [" + r.code + "]"
	}
	if num != 0 {
		tail += fmt.Sprintf(" (%d)", num)
	}
	tail += r.ext
	return trimBytes(r.base, p.rules.MaxNameBytes-len(tail)) + tail
}

func (p *planner) dst(r *row) string {
	return join(append(append([]string{p.rules.DestRoot}, r.parts...), p.name(r, r.num))...)
}

func (p *planner) groups(rows []*row) [][]*row {
	var order []string
	by := map[string][]*row{}
	for _, r := range rows {
		k := Fold(p.dst(r))
		if _, ok := by[k]; !ok {
			order = append(order, k)
		}
		by[k] = append(by[k], r)
	}
	var out [][]*row
	for _, k := range order {
		if len(by[k]) > 1 {
			out = append(out, by[k])
		}
	}
	return out
}

// rank is how well a file's current name already fits its group: holding
// the plain name, holding "name (k)", or neither. Replans then keep names.
func (p *planner) rank(r *row) [2]int {
	cur := Fold(basename(r.src))
	plain := p.name(r, 0)
	if cur == Fold(plain) {
		return [2]int{0, 0}
	}
	stem, ext := splitExt(plain)
	re := regexp.MustCompile(`^` + regexp.QuoteMeta(Fold(stem)) + ` \(([0-9]+)\)` + regexp.QuoteMeta(Fold(ext)) + `$`)
	if m := re.FindStringSubmatch(cur); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return [2]int{1, n}
		}
	}
	return [2]int{2, 0}
}

func (p *planner) collisions(rows []*row) error {
	// Resolution, only when it tells the copies apart and no copy already
	// holds the plain name.
	for _, g := range p.groups(rows) {
		if slices.ContainsFunc(g, func(r *row) bool { return p.rank(r) == [2]int{0, 0} }) {
			continue
		}
		heights := map[int]bool{}
		for _, r := range g {
			heights[r.height] = true
		}
		if len(heights) < 2 {
			continue
		}
		for _, r := range g {
			if r.height != 0 && !r.unidentified() {
				r.suffix = append(r.suffix, fmt.Sprintf(" [%dp]", r.height))
				r.notes = append(r.notes, "collision")
			}
		}
	}
	// Then (2), (3), ...: current names are kept, the rest ordered by oshash.
	for _, g := range p.groups(rows) {
		ranks := map[*row][2]int{}
		for _, r := range g {
			ranks[r] = p.rank(r)
		}
		slices.SortStableFunc(g, func(a, b *row) int {
			ra, rb := ranks[a], ranks[b]
			return cmp.Or(cmp.Compare(ra[0], rb[0]), cmp.Compare(ra[1], rb[1]),
				strings.Compare(a.oshash, b.oshash), strings.Compare(a.src, b.src))
		})
		for i, r := range g {
			if i > 0 {
				r.num = i + 1
			}
			r.notes = append(r.notes, "numbered")
		}
	}
	if clash := p.groups(rows); len(clash) > 0 {
		var lines []string
		for _, g := range clash {
			var srcs []string
			for _, r := range g {
				srcs = append(srcs, r.src)
			}
			lines = append(lines, p.dst(g[0])+" <- "+strings.Join(srcs, ", "))
		}
		return fmt.Errorf("%w:\n%s", ErrDuplicates, strings.Join(lines, "\n"))
	}
	return nil
}
