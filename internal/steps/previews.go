package steps

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Anastylosis/Apograph/internal/server"
)

// Previews copies the source's generated previews and sprites of the
// placed files into the destination's generated folder, when both servers
// name them alike. Files already there are kept. It returns how many it
// copied. Generated files are not journaled: they are the server's cache.
// Files rsync could not read (a server writing them for itself alone) are
// left for the destination to generate, and named in the warning.
func Previews(ctx context.Context, env *Env, srcGenerated, dstGenerated string, placed []*Item) (n int, warning string, err error) {
	var list strings.Builder
	for _, it := range placed {
		f := server.File{Oshash: it.Oshash}
		want, err := env.Src.PreviewFiles(ctx, f)
		if err != nil {
			return 0, "", err
		}
		got, err := env.Dst.PreviewFiles(ctx, f)
		if err != nil {
			return 0, "", err
		}
		if len(want) == 0 || !slices.Equal(want, got) {
			continue
		}
		for _, rel := range want {
			if _, err := env.SrcFS.Stat(ctx, path.Join(srcGenerated, rel)); err == nil {
				list.WriteString(rel)
				list.WriteByte(0)
			}
		}
	}
	if list.Len() == 0 {
		return 0, "", nil
	}
	// Folder times are left alone: the server owns its folders.
	err = env.push(ctx, srcGenerated, dstGenerated, list.String(), append(env.limit(1), "-rt", "--omit-dir-times", "--ignore-existing"), func(line string) {
		if !strings.HasSuffix(line, "/") {
			n++
		}
	})
	var exit interface{ ExitStatus() int }
	if errors.As(err, &exit) && (exit.ExitStatus() == 23 || exit.ExitStatus() == 24) {
		return n, "some generated files could not be copied (unreadable or gone): " + firstLines(err.Error(), 3), nil
	}
	return n, "", err
}

func firstLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = append(lines[:n], fmt.Sprintf("... %d more", len(lines)-n))
	}
	return strings.Join(lines, "; ")
}
