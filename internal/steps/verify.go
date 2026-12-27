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
	checks := make([]Check, len(rows))
	srcDirs := map[string][]files.Info{}
	for i, r := range rows {
		c := &checks[i]
		*c = Check{Src: r.Src, Size: r.Size, Oshash: r.Oshash}
		sc, ok := dstScenes[r.Oshash]
		if !ok {
			c.Problem = "the destination has no file with this oshash"
			continue
		}
		if err := env.onDestination(ctx, c, sc); err != nil {
			if fatal(ctx, err) {
				return checks, err
			}
			c.Problem = "cannot be checked: " + oneLine(err)
			continue
		}
		if c.Problem != "" {
			continue
		}
		// Files in the unidentified folder are given no source metadata on
		// purpose; elsewhere what the source had must have come over.
		unnamed := env.Rules.UnidentifiedDir != "" && strings.Contains(c.Dst, "/"+env.Rules.UnidentifiedDir+"/")
		if !unnamed && hasMetadata(srcScenes[r.SceneID]) && !hasMetadata(sc) {
			c.Problem = "the destination scene has no metadata yet; the source scene has"
			continue
		}
		if err := env.sidecarTwins(ctx, c, srcDirs); err != nil {
			return checks, err
		}
	}
	if checksum {
		if err := env.checksums(ctx, checks); err != nil {
			return checks, err
		}
	}
	return checks, nil
}

// onDestination finds the destination's file with c's oshash on its disk,
// at c's size, and checks the source file is still c's size.
func (env *Env) onDestination(ctx context.Context, c *Check, sc server.Scene) error {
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
		info, err := env.DstFS.Stat(ctx, p)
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
		c.Problem = "the destination server lists " + candidates[0] + " but it is not on disk"
		return nil
	}
	if c.Problem != "" {
		return nil
	}
	if env.SameHost && c.Dst == c.Src {
		c.Problem = "the source file is the destination file"
		return nil
	}
	return env.unchanged(ctx, c)
}

// unchanged checks that the source file is still c's size.
func (env *Env) unchanged(ctx context.Context, c *Check) error {
	info, err := env.SrcFS.Stat(ctx, c.Src)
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

// sidecarTwins lists the subtitles beside c.Src that the destination has,
// byte for byte, beside c.Dst. One that cannot be read stays where it is.
func (env *Env) sidecarTwins(ctx context.Context, c *Check, dirs map[string][]files.Info) error {
	dir := path.Dir(c.Src)
	entries, ok := dirs[dir]
	if !ok {
		var err error
		if entries, err = env.SrcFS.ReadDir(ctx, dir); err != nil {
			if fatal(ctx, err) {
				return err
			}
			env.logf("subtitles beside %s stay: %v", c.Src, err)
		}
		dirs[dir] = entries
	}
	for _, suffix := range files.Sidecars(entries, c.Src) {
		src := files.WithSuffix(c.Src, suffix)
		theirs, err := env.DstFS.ReadFile(ctx, files.WithSuffix(c.Dst, suffix))
		if errors.Is(err, files.ErrNotExist) {
			continue
		}
		var ours []byte
		if err == nil {
			ours, err = env.SrcFS.ReadFile(ctx, src)
		}
		if err != nil {
			if fatal(ctx, err) {
				return err
			}
			env.logf("%s stays: %v", src, err)
			continue
		}
		if bytes.Equal(ours, theirs) {
			c.Sidecars = append(c.Sidecars, src)
		}
	}
	return nil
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
	for i := range checks {
		c := &checks[i]
		if !c.Verified() {
			continue
		}
		src, srcErr := files.Oshash(ctx, env.SrcFS, c.Src)
		dst, dstErr := files.Oshash(ctx, env.DstFS, c.Dst)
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
		env.logf("verify: %d/%d", i+1, len(checks))
	}
	return ctx.Err()
}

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
func freeAside(ctx context.Context, fs files.FS, dir, day, src string) (string, error) {
	folder := day
	for n := 2; ; n++ {
		to := QuarantinePath(dir, folder, src)
		err := files.Taken(ctx, fs, to, "")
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
}

// Quarantine moves each verified source file, with its sidecars, into the
// source's quarantine folder for day, journaled, and removes the source
// folders it empties.
func Quarantine(ctx context.Context, env *Env, dir, day string, checks []Check) (Quarantined, error) {
	var q Quarantined
	var errs []error
	for _, c := range checks {
		if !c.Verified() {
			continue
		}
		aside, err := freeAside(ctx, env.SrcFS, dir, day, c.Src)
		if err == nil {
			err = env.Journal.Move(ctx, "source", env.SrcFS, c.Src, aside)
		}
		if err != nil {
			errs = append(errs, err)
			if ctx.Err() != nil || errors.Is(err, files.ErrHalfDone) || errors.Is(err, ssh.ErrDown) {
				break
			}
			continue
		}
		q.Files++
		q.Bytes += c.Size
		if c.Instead != "" {
			if err := env.writeRecord(ctx, "source", env.SrcFS, aside, record{Kept: c.Instead, Path: c.Dst}); err != nil {
				errs = append(errs, err)
			}
		}
		for _, sc := range c.Sidecars {
			if err := env.Journal.Move(ctx, "source", env.SrcFS, sc, path.Join(path.Dir(aside), path.Base(sc))); err != nil {
				errs = append(errs, err)
			}
		}
		env.removeEmptySource(ctx, path.Dir(c.Src))
	}
	return q, errors.Join(errs...)
}

// removeEmptySource removes dir and its parents while they are empty, up to
// the source root they are under.
func (env *Env) removeEmptySource(ctx context.Context, dir string) {
	prefix, _, ok := env.SrcPaths.Resolve(env.SrcPaths.ToServer(dir))
	if !ok {
		return
	}
	root := strings.TrimSuffix(env.SrcPaths.ToHost(prefix), "/") + "/"
	for d := dir; strings.HasPrefix(d, root); d = path.Dir(d) {
		if env.SrcFS.Remove(ctx, d) != nil {
			return
		}
	}
}
