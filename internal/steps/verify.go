package steps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/plan"
	"github.com/Anastylosis/Apograph/internal/server"
)

// Check is one source file checked against its copy on the destination.
type Check struct {
	// Src and Dst are host paths.
	Src    string `json:"source"`
	Dst    string `json:"destination,omitempty"`
	Size   int64  `json:"size"`
	Oshash string `json:"oshash"`
	// Sidecars are subtitle files beside Src whose twins beside Dst are
	// the same bytes; they go with it.
	Sidecars []string `json:"sidecars,omitempty"`
	// Bring are subtitle files beside Src that the destination lacks:
	// BringSubtitles copies them beside Dst.
	Bring []string `json:"subtitles_to_bring,omitempty"`
	// Left are subtitle files that stay on the source without their video.
	Left []string `json:"subtitles_left,omitempty"`
	// Instead is the oshash of another encode of the scene, at Dst, that the
	// config keeps in this file's place.
	Instead string `json:"kept_instead,omitempty"`
	// Checksum is the sha256 both hosts computed, once they have.
	Checksum string `json:"sha256,omitempty"`
	// Problem says why the file is not verified; empty when it is.
	Problem string `json:"problem,omitempty"`
}

// Verified reports whether nothing speaks against the copy.
func (c *Check) Verified() bool { return c.Problem == "" }

// Verify checks each source file against the destination: the destination
// server has a file with its oshash, that file is on the destination's disk
// with the same size, the destination scene has metadata when the source
// scene had some (outside the unidentified folder), and, with checksum, a
// sha256 computed on each host matches. The server is asked only where the
// copy is: the verdict comes from the disks.
func Verify(ctx context.Context, env *Env, rows []plan.Row, inputs []plan.Input, checksum bool) ([]Check, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	srcScenes := map[string]server.Scene{}
	for _, in := range inputs {
		srcScenes[in.Scene.ID] = in.Scene
	}
	var hashes []string
	for _, r := range rows {
		if !slices.Contains(hashes, r.Oshash) {
			hashes = append(hashes, r.Oshash)
		}
	}
	dstScenes, err := env.Dst.ScenesByOshash(ctx, hashes)
	if err != nil {
		return nil, fmt.Errorf("destination scenes: %w", err)
	}
	pending, err := env.Waiting.Read()
	if err != nil {
		return nil, err
	}
	waiting := map[string]bool{}
	for _, p := range pending {
		waiting[p.Oshash] = true
	}
	checks := make([]Check, len(rows))
	onSrc, onDst := files.NewListings(env.SrcFS), files.NewListings(env.DstFS)
	step := env.progress("checking copies", len(rows))
	err = each(ctx, lookers, len(rows), func(i int) error {
		defer step()
		r := rows[i]
		checks[i] = Check{Src: r.Src, Size: r.Size, Oshash: r.Oshash}
		return env.verify(ctx, onSrc, onDst, &checks[i], srcScenes[r.SceneID], dstScenes, waiting)
	})
	if err != nil {
		return checks, err
	}
	if checksum {
		if err := env.checksums(ctx, checks); err != nil {
			return checks, err
		}
	}
	return checks, nil
}

// verify is Verify for one file, without the checksum. An error is one that
// stops the whole step.
func (env *Env) verify(ctx context.Context, onSrc, onDst *files.Listings, c *Check, src server.Scene, dstScenes map[string]server.Scene, waiting map[string]bool) error {
	sc, ok := dstScenes[c.Oshash]
	if !ok {
		c.Problem = "the destination has no file with this oshash"
		return nil
	}
	if err := env.onDestination(ctx, onSrc, onDst, c, sc); err != nil {
		if fatal(ctx, err) {
			return err
		}
		c.Problem = "cannot be checked: " + oneLine(err)
	}
	if c.Problem != "" {
		return nil
	}
	if waiting[c.Oshash] {
		c.Problem = "its metadata has not all been brought over yet; the next run does that first"
		return nil
	}
	// Files in the unidentified folder may be given none on purpose;
	// elsewhere what the source had must have come over.
	unnamed := env.Rules.UnidentifiedDir != "" && strings.Contains(c.Dst, "/"+env.Rules.UnidentifiedDir+"/")
	if !unnamed && hasMetadata(src) && !hasMetadata(sc) {
		c.Problem = "the destination scene has no metadata yet; the source scene has"
		return nil
	}
	return env.sidecarTwins(ctx, onSrc, onDst, c)
}

// onDestination finds the destination's file with c's oshash on its disk,
// at c's size, and checks the source file is still c's size.
func (env *Env) onDestination(ctx context.Context, onSrc, onDst *files.Listings, c *Check, sc server.Scene) error {
	var candidates []string
	for _, f := range sc.Files {
		if f.Oshash == c.Oshash && !env.inPassing(env.DstPaths.ToHost(f.Path)) {
			candidates = append(candidates, env.DstPaths.ToHost(f.Path))
		}
	}
	if len(candidates) == 0 {
		c.Problem = "the destination scene lists no file with this oshash"
		return nil
	}
	for _, p := range candidates {
		info, err := onDst.Stat(ctx, p)
		if errors.Is(err, files.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Size != c.Size {
			c.Dst = p
			c.Problem = fmt.Sprintf("%s is %d bytes on the destination, %d on the source", p, info.Size, c.Size)
			continue
		}
		c.Dst, c.Problem = p, ""
		break
	}
	if c.Dst == "" {
		c.Problem = "the destination server lists " + candidates[0] + " but it is not on disk; run a clean on the destination server, then run this again"
		return nil
	}
	if c.Problem != "" {
		return nil
	}
	if env.SameHost && c.Dst == c.Src {
		c.Problem = "the source file is the destination file"
		return nil
	}
	return env.unchanged(ctx, onSrc, c)
}

// unchanged checks that the source file is still c's size.
func (env *Env) unchanged(ctx context.Context, onSrc *files.Listings, c *Check) error {
	info, err := onSrc.Stat(ctx, c.Src)
	switch {
	case errors.Is(err, files.ErrNotExist):
		c.Problem = "the source file is gone"
	case err != nil:
		return err
	case info.Size != c.Size:
		c.Problem = fmt.Sprintf("the source file is %d bytes now, %d when selected", info.Size, c.Size)
	}
	return nil
}

// hasMetadata says whether a scene carries more than its file: a stash-box
// id, a title other than the file's name, a studio or performers.
func hasMetadata(sc server.Scene) bool {
	if len(sc.StashIDs) > 0 || sc.Studio != nil || len(sc.Performers) > 0 {
		return true
	}
	if sc.Title == "" {
		return false
	}
	for _, f := range sc.Files {
		base := path.Base(f.Path)
		if sc.Title == base || sc.Title == strings.TrimSuffix(base, path.Ext(base)) {
			return false
		}
	}
	return true
}

// sidecarTwins sorts the subtitles beside c.Src: those the destination has,
// byte for byte, beside c.Dst; those it lacks; and those that stay, because
// another file has the name there or Dst is another encode, which may be
// timed differently. One that cannot be read stays too.
func (env *Env) sidecarTwins(ctx context.Context, onSrc, onDst *files.Listings, c *Check) error {
	entries, err := onSrc.Dir(ctx, path.Dir(c.Src))
	if err != nil {
		if fatal(ctx, err) {
			return err
		}
		env.logf("subtitles beside %s stay: %v", c.Src, err)
	}
	for _, suffix := range files.Sidecars(entries, c.Src) {
		src := files.WithSuffix(c.Src, suffix)
		same, err := env.sameBytes(ctx, onSrc, onDst, src, files.WithSuffix(c.Dst, suffix))
		if err != nil {
			if fatal(ctx, err) {
				return err
			}
			env.logf("%s stays: %v", src, err)
			c.Left = append(c.Left, src)
			continue
		}
		if same {
			c.Sidecars = append(c.Sidecars, src)
			continue
		}
		taken, err := conflict(ctx, onDst, files.WithSuffix(c.Dst, suffix))
		if err != nil && fatal(ctx, err) {
			return err
		}
		if err == nil && taken == "" && c.Instead == "" && env.Sidecars {
			c.Bring = append(c.Bring, src)
		} else {
			c.Left = append(c.Left, src)
		}
	}
	return nil
}

// BringSubtitles copies the subtitles the destination lacks beside its copy
// of the video, journaled, and has the server attach them. A brought
// one then goes to the quarantine with its video; one that cannot be brought
// stays. It returns how many came over.
func BringSubtitles(ctx context.Context, env *Env, checks []Check) (int, error) {
	n := 0
	var videos []string
	for i := range checks {
		c := &checks[i]
		if !c.Verified() {
			continue
		}
		todo := c.Bring
		c.Bring = nil
		for _, src := range todo {
			suffix := strings.TrimPrefix(src, files.WithSuffix(c.Src, ""))
			if err := env.bring(ctx, src, files.WithSuffix(c.Dst, suffix)); err != nil {
				if fatal(ctx, err) {
					return n, err
				}
				env.logf("%s stays: %v", src, err)
				c.Left = append(c.Left, src)
				continue
			}
			n++
			c.Sidecars = append(c.Sidecars, src)
			if v := env.DstPaths.ToServer(c.Dst); !slices.Contains(videos, v) {
				videos = append(videos, v)
			}
		}
	}
	if len(videos) == 0 {
		return n, nil
	}
	if err := env.Dst.AttachSubtitles(ctx, videos); err != nil {
		if fatal(ctx, err) {
			return n, err
		}
		env.logf("the subtitles are in place, but the destination could not scan for them: %v", err)
	}
	return n, nil
}

// bring copies one subtitle to the destination and reads it back.
func (env *Env) bring(ctx context.Context, src, dst string) error {
	data, err := env.SrcFS.ReadFile(ctx, src)
	if err != nil {
		return err
	}
	if err := env.Journal.Write(ctx, "destination", env.DstFS, dst, data); err != nil {
		return err
	}
	back, err := env.DstFS.ReadFile(ctx, dst)
	if err != nil {
		return err
	}
	if !bytes.Equal(back, data) {
		return fmt.Errorf("%s does not read back as written", dst)
	}
	return nil
}

// sameBytes compares two small files, reading them only when their sizes
// match. No file at dst is no match.
func (env *Env) sameBytes(ctx context.Context, onSrc, onDst *files.Listings, src, dst string) (bool, error) {
	there, err := onDst.Stat(ctx, dst)
	if errors.Is(err, files.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	here, err := onSrc.Stat(ctx, src)
	if err != nil || here.Size != there.Size {
		return false, err
	}
	theirs, err := env.DstFS.ReadFile(ctx, dst)
	if err != nil {
		return false, err
	}
	ours, err := env.SrcFS.ReadFile(ctx, src)
	return err == nil && bytes.Equal(ours, theirs), err
}

// checksumWorkers is how many files each host hashes at once: the disks
// are the limit.
const checksumWorkers = 2

// checksums has both hosts compute the sha256 of each verified file, at the
// same time, and marks a file whose sums differ or cannot be computed. Only
// a cut or a lost host fails it as a whole.
func (env *Env) checksums(ctx context.Context, checks []Check) error {
	dst, ok := env.DstFS.(files.Runner)
	if !ok {
		return errors.New("the destination host cannot run sha256sum")
	}
	var todo []int
	var total int64
	for i := range checks {
		if checks[i].Verified() {
			todo = append(todo, i)
			total += checks[i].Size
		}
	}
	var (
		mu   sync.Mutex
		done int
		errs []error
		wg   sync.WaitGroup
		next = make(chan int)
	)
	workers := checksumWorkers
	var srcNice, dstNice []string
	if env.Gentle {
		workers = 1
		srcNice, dstNice = lowPriority(ctx, env.SrcFS), lowPriority(ctx, dst)
	}
	for range workers {
		wg.Go(func() {
			for i := range next {
				c := &checks[i]
				var srcSum, dstSum string
				var srcErr, dstErr error
				var pair sync.WaitGroup
				pair.Go(func() { srcSum, srcErr = sha256(ctx, env.SrcFS, srcNice, c.Src) })
				pair.Go(func() { dstSum, dstErr = sha256(ctx, dst, dstNice, c.Dst) })
				pair.Wait()
				mu.Lock()
				switch {
				case srcErr != nil || dstErr != nil:
					err := errors.Join(srcErr, dstErr)
					if fatal(ctx, err) {
						errs = append(errs, err)
					}
					c.Problem = "the checksum could not be computed: " + oneLine(err)
				case srcSum != dstSum:
					c.Problem = fmt.Sprintf("the contents differ: sha256 %s on the source, %s on the destination", srcSum, dstSum)
				default:
					c.Checksum = srcSum
				}
				done++
				env.logf("verify: %d/%d", done, len(todo))
				mu.Unlock()
			}
		})
	}
	for _, i := range todo {
		if ctx.Err() != nil {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.Join(errs...)
}

// ConfirmOshash computes the oshash of each verified check's two files again,
// from the disks, and marks a file whose hashes differ from the one the
// servers gave. It stands in for the checksum where that is skipped.
func ConfirmOshash(ctx context.Context, env *Env, checks []Check) error {
	var todo []*Check
	for i := range checks {
		if checks[i].Verified() {
			todo = append(todo, &checks[i])
		}
	}
	var done atomic.Int64
	return each(ctx, hashers, len(todo), func(i int) error {
		c := todo[i]
		var src, dst string
		var srcErr, dstErr error
		var pair sync.WaitGroup
		pair.Go(func() { src, srcErr = files.Oshash(ctx, env.SrcFS, c.Src) })
		pair.Go(func() { dst, dstErr = files.Oshash(ctx, env.DstFS, c.Dst) })
		pair.Wait()
		switch {
		case srcErr != nil || dstErr != nil:
			err := errors.Join(srcErr, dstErr)
			if fatal(ctx, err) {
				return err
			}
			c.Problem = "the oshash could not be computed: " + oneLine(err)
		case src != c.Oshash || dst != c.Oshash:
			c.Problem = fmt.Sprintf("the oshash on disk is %s on the source and %s on the destination, %s on the servers", src, dst, c.Oshash)
		}
		env.logf("verify: %d/%d", done.Add(1), len(todo))
		return nil
	})
}

// hashers is how many files get an oshash at once: two seeks each.
const hashers = 4

// fatal says whether an error stops the whole step rather than one file:
// a cut, or a lost host.
func fatal(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, ssh.ErrDown) || errors.Is(err, context.Canceled)
}

func oneLine(err error) string { return strings.Join(strings.Fields(err.Error()), " ") }

// lowPriority is the command prefix giving a command the lowest CPU and
// disk priority the host can: ionice is missing on some.
func lowPriority(ctx context.Context, r files.Runner) []string {
	for _, prefix := range [][]string{{"nice", "-n", "19", "ionice", "-c", "3"}, {"nice", "-n", "19"}} {
		if _, err := r.Run(ctx, append(slices.Clone(prefix), "true")...); err == nil {
			return prefix
		}
	}
	return nil
}

func sha256(ctx context.Context, r files.Runner, prefix []string, p string) (string, error) {
	out, err := r.Run(ctx, append(slices.Clone(prefix), "sha256sum", p)...)
	if err != nil {
		return "", err
	}
	sum, _, _ := strings.Cut(strings.TrimPrefix(string(out), `\`), " ")
	if len(sum) != 64 {
		return "", fmt.Errorf("sha256sum %s: unexpected output %q", p, out)
	}
	return sum, nil
}

// QuarantineDay is the folder of one day's quarantine.
func QuarantineDay(dir, day string) string { return path.Join(dir, day) }

// QuarantinePath is where src goes in the quarantine folder of day: its
// whole host path below it, so restoring is a move back.
func QuarantinePath(dir, day, src string) string {
	return path.Join(dir, day, strings.TrimPrefix(path.Clean(src), "/"))
}

// freeAside is QuarantinePath in the first of day, day_2, day_3... that has
// no file of this path yet: one path can be set aside twice in a day.
func freeAside(ctx context.Context, disk *files.Listings, dir, day, src string) (string, error) {
	folder := day
	for n := 2; ; n++ {
		to := QuarantinePath(dir, folder, src)
		err := disk.Taken(ctx, to, "")
		if !errors.Is(err, files.ErrExist) {
			return to, err
		}
		folder = fmt.Sprintf("%s_%d", day, n)
	}
}

// ParseDay reads a day folder's name, with or without its number.
func ParseDay(name string) (time.Time, error) {
	day, n, numbered := strings.Cut(name, "_")
	if numbered {
		if i, err := strconv.Atoi(n); err != nil || i < 2 || strconv.Itoa(i) != n {
			return time.Time{}, fmt.Errorf("%q is not a day like 2026-12-20", name)
		}
	}
	t, err := time.Parse(DayLayout, day)
	if err != nil {
		return t, fmt.Errorf("%q is not a day like 2026-12-20", name)
	}
	return t, nil
}

// Quarantined is what Quarantine moved.
type Quarantined struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
	// Moved are the videos, by the path they had.
	Moved []string `json:"-"`
}

// Quarantine moves each verified source file, with its sidecars, into the
// source's quarantine folder for day, journaled, and removes the source
// folders it empties. It goes by groups, each moved by one command.
func Quarantine(ctx context.Context, env *Env, dir, day string, checks []Check) (Quarantined, error) {
	var q Quarantined
	var errs []error
	todo := slices.DeleteFunc(slices.Clone(checks), func(c Check) bool { return !c.Verified() })
	disk := files.NewListings(env.SrcFS)
	n := 0
	for group := range slices.Chunk(todo, groupFiles) {
		err := env.quarantineGroup(ctx, disk, dir, day, group, &q)
		if err != nil {
			errs = append(errs, err)
			if stops(ctx, err) {
				break
			}
		}
		n += len(group)
		env.logf("quarantine: %d/%d", n, len(todo))
	}
	return q, errors.Join(errs...)
}

// quarantineGroup moves the videos first; what goes with one follows only
// once it has moved.
func (env *Env) quarantineGroup(ctx context.Context, disk *files.Listings, dir, day string, group []Check, q *Quarantined) error {
	var errs []error
	var acts []files.Act
	var of []Check
	for _, c := range group {
		aside, err := freeAside(ctx, disk, dir, day, c.Src)
		if err != nil {
			errs = append(errs, err)
			if stops(ctx, err) {
				return errors.Join(errs...)
			}
			continue
		}
		acts, of = append(acts, files.Act{Op: files.ActMove, From: c.Src, To: aside}), append(of, c)
	}
	var follow []files.Act
	var left []string
	for i, err := range env.Journal.Group(ctx, "source", env.SrcFS, disk, acts) {
		if err != nil {
			errs = append(errs, err)
			continue
		}
		c, aside := of[i], acts[i].To
		q.Files++
		q.Bytes += c.Size
		q.Moved = append(q.Moved, c.Src)
		left = append(left, c.Src)
		if c.Instead != "" {
			a, err := recordAct(aside, record{Kept: c.Instead, Path: c.Dst})
			if err != nil {
				errs = append(errs, err)
				continue
			}
			follow = append(follow, a)
		}
		for _, sc := range c.Sidecars {
			follow = append(follow, files.Act{Op: files.ActMove, From: sc, To: path.Join(path.Dir(aside), path.Base(sc))})
		}
	}
	if err := errors.Join(errs...); err != nil && stops(ctx, err) {
		return err
	}
	errs = append(errs, env.Journal.Group(ctx, "source", env.SrcFS, disk, follow)...)
	if err := errors.Join(errs...); err != nil && stops(ctx, err) {
		return err
	}
	for root, paths := range env.bySourceRoot(left) {
		errs = append(errs, env.pruneAbove(ctx, "source", env.SrcFS, disk, paths, root))
	}
	return errors.Join(errs...)
}

// bySourceRoot sorts source paths by the library root they are under.
func (env *Env) bySourceRoot(paths []string) map[string][]string {
	out := map[string][]string{}
	for _, p := range paths {
		if prefix, _, ok := env.SrcPaths.Resolve(env.SrcPaths.ToServer(p)); ok {
			root := env.SrcPaths.ToHost(prefix)
			out[root] = append(out[root], p)
		}
	}
	return out
}
