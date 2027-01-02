// Package memserver is a server.Server held in memory, for tests.
package memserver

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/Anastylosis/Apograph/internal/server"
)

// Server keeps scenes, performers, studios and tags by id. Scenes refer to
// performers, studios and tags by id; Scene() resolves them.
type Server struct {
	mu         sync.Mutex
	scenes     map[string]*scene
	performers map[string]*server.Performer
	studios    map[string]*studio
	tags       map[string]string
	next       int

	Boxes  []server.Box
	Libs   []string
	Covers map[string][]byte
	// Pictures are performers' and studios' by "performer <id>" and so on.
	Pictures map[string][]byte
	// OnFill runs for each FillPerformer.
	OnFill func(s *Server, id string, entry server.StashID) error
	// OnScan runs for each Scan; a test makes the scanned files appear.
	OnScan func(s *Server, paths []string) error
	// OnIdentify runs for each Identify.
	OnIdentify func(s *Server, sceneIDs []string, o server.IdentifyOptions) error
	// OnUpdate runs before each UpdateScene; an error refuses it.
	OnUpdate   func(s *Server, id string, u server.SceneUpdate) error
	Scanned    [][]string
	Identified [][]string
	Generated  []string
	Tagged     [][3]string
}

type scene struct {
	server.Scene
	studio     string
	performers []string
	tags       []string
}

type studio struct {
	name     string
	parent   string
	stashIDs []server.StashID
}

var _ server.Server = (*Server)(nil)

func New() *Server {
	return &Server{
		scenes: map[string]*scene{}, performers: map[string]*server.Performer{},
		studios: map[string]*studio{}, tags: map[string]string{}, Covers: map[string][]byte{}, Pictures: map[string][]byte{},
	}
}

func (s *Server) id() string {
	s.next++
	return strconv.Itoa(s.next)
}

// AddStudio adds a studio under parent ("" for none) and returns its id.
func (s *Server) AddStudio(name, parent string, ids ...server.StashID) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.id()
	s.studios[id] = &studio{name: name, parent: parent, stashIDs: ids}
	return id
}

func (s *Server) AddPerformer(name, gender string, ids ...server.StashID) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.id()
	s.performers[id] = &server.Performer{ID: id, Name: name, Gender: gender, StashIDs: ids}
	return id
}

func (s *Server) AddTag(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.id()
	s.tags[id] = name
	return id
}

// AddScene stores sc; its Studio, Performers and Tags are ignored in favour
// of the ids given. It returns the scene's id.
func (s *Server) AddScene(sc server.Scene, studioID string, performerIDs, tagIDs []string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sc.ID == "" {
		sc.ID = s.id()
	}
	for i := range sc.Files {
		if sc.Files[i].ID == "" {
			sc.Files[i].ID = s.id()
		}
	}
	s.scenes[sc.ID] = &scene{Scene: sc, studio: studioID, performers: performerIDs, tags: tagIDs}
	return sc.ID
}

func (s *Server) studioChain(id string) *server.Studio {
	st, ok := s.studios[id]
	if !ok {
		return nil
	}
	return &server.Studio{ID: id, Name: st.name, StashIDs: st.stashIDs, Parent: s.studioChain(st.parent)}
}

func (s *Server) resolve(sc *scene) server.Scene {
	out := sc.Scene
	out.Files = slices.Clone(sc.Files)
	out.Studio = s.studioChain(sc.studio)
	out.Performers, out.Tags = nil, nil
	for _, p := range sc.performers {
		if pf, ok := s.performers[p]; ok {
			out.Performers = append(out.Performers, *pf)
		}
	}
	for _, t := range sc.tags {
		out.Tags = append(out.Tags, s.tags[t])
	}
	return out
}

// Scene is one scene as the server would return it.
func (s *Server) Scene(id string) (server.Scene, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc, ok := s.scenes[id]
	if !ok {
		return server.Scene{}, false
	}
	return s.resolve(sc), true
}

// Scenes is every scene, by id.
func (s *Server) Scenes() []server.Scene {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []server.Scene
	for _, sc := range s.scenes {
		out = append(out, s.resolve(sc))
	}
	slices.SortFunc(out, func(a, b server.Scene) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// Names lists the performers, studios and tags that exist.
func (s *Server) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, p := range s.performers {
		out = append(out, "performer "+p.Name)
	}
	for _, st := range s.studios {
		out = append(out, "studio "+st.name)
	}
	for _, t := range s.tags {
		out = append(out, "tag "+t)
	}
	slices.Sort(out)
	return out
}

func (s *Server) Kind() string { return "memory" }

func (s *Server) Libraries(context.Context) ([]string, error) { return s.Libs, nil }

func (s *Server) Info(context.Context) (server.Info, error) {
	return server.Info{Version: "1", Tested: "1", Scenes: len(s.scenes)}, nil
}

func (s *Server) Lacks() map[server.Capability]string { return nil }

func (s *Server) AnyFile(context.Context) (server.File, bool, error) {
	for _, sc := range s.Scenes() {
		if len(sc.Files) > 0 {
			return sc.Files[0], true, nil
		}
	}
	return server.File{}, false, nil
}

func (s *Server) ScenesByPerformer(_ context.Context, name string) ([]server.Scene, error) {
	var out []server.Scene
	found := false
	for _, sc := range s.Scenes() {
		for _, p := range sc.Performers {
			if p.Name == name {
				found = true
				out = append(out, sc)
				break
			}
		}
	}
	for _, p := range s.performers {
		found = found || p.Name == name
	}
	if !found {
		return nil, fmt.Errorf("performer %q: %w", name, server.ErrNotFound)
	}
	return out, nil
}

func (s *Server) ScenesByStudio(_ context.Context, name string) ([]server.Scene, error) {
	var out []server.Scene
	found := false
	for _, sc := range s.Scenes() {
		for st := sc.Studio; st != nil; st = st.Parent {
			if st.Name == name {
				found = true
				out = append(out, sc)
				break
			}
		}
	}
	for _, st := range s.studios {
		found = found || st.name == name
	}
	if !found {
		return nil, fmt.Errorf("studio %q: %w", name, server.ErrNotFound)
	}
	return out, nil
}

func (s *Server) OshashPaths(_ context.Context, hashes []string) (map[string][]string, error) {
	out := map[string][]string{}
	for _, sc := range s.Scenes() {
		for _, f := range sc.Files {
			if slices.Contains(hashes, f.Oshash) {
				out[f.Oshash] = append(out[f.Oshash], f.Path)
			}
		}
	}
	return out, nil
}

func (s *Server) ScenesByOshash(_ context.Context, hashes []string) (map[string]server.Scene, error) {
	out := map[string]server.Scene{}
	for _, sc := range s.Scenes() {
		for _, f := range sc.Files {
			if slices.Contains(hashes, f.Oshash) {
				out[f.Oshash] = sc
			}
		}
	}
	return out, nil
}

func (s *Server) ScenesByStashID(_ context.Context, ids []string) (map[string][]server.Scene, error) {
	out := map[string][]server.Scene{}
	for _, sc := range s.Scenes() {
		for _, id := range sc.StashIDs {
			if slices.Contains(ids, id.ID) {
				out[id.ID] = append(out[id.ID], sc)
			}
		}
	}
	return out, nil
}

func (s *Server) AbsorbScene(_ context.Context, into, from, fileID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	to := s.scenes[into]
	if to == nil || s.scenes[from] == nil {
		return server.ErrNotFound
	}
	if from != into {
		to.Files = append(to.Files, s.scenes[from].Files...)
		delete(s.scenes, from)
	}
	slices.SortStableFunc(to.Files, func(a, b server.File) int {
		switch fileID {
		case a.ID:
			return -1
		case b.ID:
			return 1
		}
		return 0
	})
	return nil
}

func (s *Server) ForgetFiles(_ context.Context, gone []server.File) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sc := range s.scenes {
		sc.Files = slices.DeleteFunc(sc.Files, func(f server.File) bool {
			return slices.ContainsFunc(gone, func(g server.File) bool { return g.Path == f.Path && g.ID == f.ID })
		})
	}
	return nil
}

func (s *Server) Scan(_ context.Context, paths []string) error {
	s.Scanned = append(s.Scanned, paths)
	if s.OnScan != nil {
		return s.OnScan(s, paths)
	}
	return nil
}

func (s *Server) ScanVideos(ctx context.Context, _, folders []string) error {
	return s.Scan(ctx, folders)
}

func (s *Server) AttachSubtitles(ctx context.Context, files []string) error {
	return s.Scan(ctx, server.Folders(files))
}

// FileByPath finds the scene holding a file, for OnScan hooks.
func (s *Server) FileByPath(p string) (sceneID string, i int, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, sc := range s.scenes {
		for i, f := range sc.Files {
			if f.Path == p {
				return id, i, true
			}
		}
	}
	return "", 0, false
}

// MoveFile updates a file's path, as a server's scan notices a rename.
func (s *Server) MoveFile(sceneID string, i int, to string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scenes[sceneID].Files[i].Path = to
}

func (s *Server) StashBoxes(context.Context) ([]server.Box, error) { return s.Boxes, nil }

func (s *Server) SetOshash(_ context.Context, path, oshash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sc := range s.scenes {
		for i := range sc.Files {
			if sc.Files[i].Path == path {
				if sc.Files[i].Oshash == "" {
					sc.Files[i].Oshash = oshash
				}
				return nil
			}
		}
	}
	return fmt.Errorf("file %s: %w", path, server.ErrNotFound)
}

func (s *Server) SetPhash(_ context.Context, fileID, phash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sc := range s.scenes {
		for i := range sc.Files {
			if sc.Files[i].ID == fileID {
				sc.Files[i].Phash = phash
				return nil
			}
		}
	}
	return fmt.Errorf("file %s: %w", fileID, server.ErrNotFound)
}

func (s *Server) Identify(_ context.Context, sceneIDs []string, o server.IdentifyOptions) error {
	s.Identified = append(s.Identified, sceneIDs)
	if s.OnIdentify != nil {
		return s.OnIdentify(s, sceneIDs, o)
	}
	return nil
}

func (s *Server) UpdateScene(_ context.Context, id string, u server.SceneUpdate) error {
	if s.OnUpdate != nil {
		if err := s.OnUpdate(s, id, u); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sc, ok := s.scenes[id]
	if !ok {
		return fmt.Errorf("scene %s: %w", id, server.ErrNotFound)
	}
	for _, f := range []struct {
		v   *string
		dst *string
	}{{u.Title, &sc.Title}, {u.Code, &sc.Code}, {u.Details, &sc.Details}, {u.Director, &sc.Director}, {u.Date, &sc.Date}} {
		if f.v != nil {
			*f.dst = *f.v
		}
	}
	if u.URLs != nil {
		sc.URLs = slices.Clone(u.URLs)
	}
	if u.StashIDs != nil {
		sc.StashIDs = slices.Clone(u.StashIDs)
	}
	if u.StudioID != nil {
		sc.studio = *u.StudioID
	}
	if u.PerformerIDs != nil {
		sc.performers = slices.Clone(u.PerformerIDs)
	}
	if u.TagIDs != nil {
		sc.tags = slices.Clone(u.TagIDs)
	}
	if u.Cover != nil {
		s.Covers[id] = u.Cover
	}
	return nil
}

func hasID(ids []server.StashID, id *server.StashID) bool {
	return id != nil && slices.Contains(ids, *id)
}

func (s *Server) EnsurePerformer(_ context.Context, name, gender string, id *server.StashID) (string, error) {
	for pid, p := range s.performers {
		if hasID(p.StashIDs, id) {
			return pid, nil
		}
	}
	for pid, p := range s.performers {
		if strings.EqualFold(p.Name, name) {
			return pid, nil
		}
	}
	var ids []server.StashID
	if id != nil {
		ids = append(ids, *id)
	}
	return s.AddPerformer(name, gender, ids...), nil
}

func (s *Server) EnsureStudio(_ context.Context, name string, id *server.StashID, parentID string) (string, error) {
	found := ""
	for sid, st := range s.studios {
		if hasID(st.stashIDs, id) {
			found = sid
		}
	}
	for sid, st := range s.studios {
		if found == "" && strings.EqualFold(st.name, name) {
			found = sid
		}
	}
	if found == "" {
		var ids []server.StashID
		if id != nil {
			ids = append(ids, *id)
		}
		return s.AddStudio(name, parentID, ids...), nil
	}
	if st := s.studios[found]; st.parent == "" && found != parentID {
		st.parent = parentID
	}
	return found, nil
}

func (s *Server) Picture(_ context.Context, k server.PictureOf, id string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Pictures[string(k)+" "+id], nil
}

func (s *Server) SetPicture(_ context.Context, k server.PictureOf, id string, picture []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Pictures[string(k)+" "+id] = picture
	return nil
}

func (s *Server) FillPerformer(_ context.Context, id string, entry server.StashID) error {
	if s.OnFill == nil {
		return nil
	}
	return s.OnFill(s, id, entry)
}

func (s *Server) EnsureTag(_ context.Context, name string) (string, error) {
	for tid, t := range s.tags {
		if strings.EqualFold(t, name) {
			return tid, nil
		}
	}
	return s.AddTag(name), nil
}

func (s *Server) Cover(_ context.Context, sceneID string) ([]byte, error) {
	return s.Covers[sceneID], nil
}

func (s *Server) SceneByID(_ context.Context, id string) (server.Scene, error) {
	sc, ok := s.Scene(id)
	if !ok {
		return sc, fmt.Errorf("scene %s: %w", id, server.ErrNotFound)
	}
	return sc, nil
}

func (s *Server) Unmatch(_ context.Context, sceneID string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc, ok := s.scenes[sceneID]
	if !ok {
		return nil, fmt.Errorf("scene %s: %w", sceneID, server.ErrNotFound)
	}
	studioID, performers, tags := sc.studio, sc.performers, sc.tags
	sc.Title, sc.Code, sc.Details, sc.Director, sc.Date = "", "", "", "", ""
	sc.URLs, sc.StashIDs, sc.studio, sc.performers, sc.tags = nil, nil, "", nil, nil
	used := func(match func(*scene) bool) bool {
		for _, other := range s.scenes {
			if match(other) {
				return true
			}
		}
		return false
	}
	var removed []string
	for _, p := range performers {
		if !used(func(o *scene) bool { return slices.Contains(o.performers, p) }) {
			removed = append(removed, "performer "+s.performers[p].Name)
			delete(s.performers, p)
		}
	}
	for st := studioID; st != ""; {
		child := false
		for _, o := range s.studios {
			child = child || o.parent == st
		}
		if child || used(func(o *scene) bool { return o.studio == st }) {
			break
		}
		removed = append(removed, "studio "+s.studios[st].name)
		next := s.studios[st].parent
		delete(s.studios, st)
		st = next
	}
	for _, t := range tags {
		if !used(func(o *scene) bool { return slices.Contains(o.tags, t) }) {
			removed = append(removed, "tag "+s.tags[t])
			delete(s.tags, t)
		}
	}
	return removed, nil
}

func (s *Server) AllScenes(context.Context) ([]server.Scene, error) { return s.Scenes(), nil }

func (s *Server) ScenesLasting(_ context.Context, durations []float64, within float64) ([]server.Scene, error) {
	return slices.DeleteFunc(s.Scenes(), func(sc server.Scene) bool {
		return !slices.ContainsFunc(sc.Files, func(f server.File) bool {
			return slices.ContainsFunc(durations, func(d float64) bool { return max(d-f.Duration, f.Duration-d) <= within })
		})
	}), nil
}

func (s *Server) Generate(_ context.Context, sceneIDs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Generated = append(s.Generated, sceneIDs...)
	return nil
}

// PreviewFiles names generated files as Stash does by oshash.
func (s *Server) PreviewFiles(_ context.Context, f server.File) ([]string, error) {
	if f.Oshash == "" {
		return nil, nil
	}
	return []string{"screenshots/" + f.Oshash + ".mp4", "vtt/" + f.Oshash + "_sprite.jpg", "vtt/" + f.Oshash + "_thumbs.vtt"}, nil
}

func (s *Server) Studios(context.Context) ([]server.StudioNode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []server.StudioNode
	for id, st := range s.studios {
		used := false
		for _, sc := range s.scenes {
			used = used || sc.studio == id
		}
		out = append(out, server.StudioNode{ID: id, Name: st.name, ParentID: st.parent, Used: used})
	}
	slices.SortFunc(out, func(a, b server.StudioNode) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (s *Server) SetStudioParent(_ context.Context, id, parentID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.studios[id]
	if !ok {
		return fmt.Errorf("studio %s: %w", id, server.ErrNotFound)
	}
	st.parent = parentID
	return nil
}

func (s *Server) DeleteStudio(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.studios[id]; !ok {
		return fmt.Errorf("studio %s: %w", id, server.ErrNotFound)
	}
	delete(s.studios, id)
	for _, st := range s.studios {
		if st.parent == id {
			st.parent = ""
		}
	}
	return nil
}

func (s *Server) TagGalleries(_ context.Context, dir, performer, studio string) (int, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Tagged = append(s.Tagged, [3]string{dir, performer, studio})
	return 1, 1, nil
}
