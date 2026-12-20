package plan

import (
	"bufio"
	"io"
	"strconv"
	"strings"
)

// TSVHeader is the first line WriteTSV writes.
const TSVHeader = "scene_id\tsrc\tdst\tnote\tsize\toshash\tstashdb_id"

// WriteTSV writes the plan one row per file, sorted by destination. The
// oshash and stash-box columns make it a manifest too.
func (p *Plan) WriteTSV(w io.Writer) error {
	bw := bufio.NewWriter(w)
	if _, err := bw.WriteString(TSVHeader + "\n"); err != nil {
		return err
	}
	for _, r := range p.Rows {
		size := ""
		if r.Size != 0 {
			size = strconv.FormatInt(r.Size, 10)
		}
		line := strings.Join([]string{r.SceneID, r.Src, r.Dst, strings.Join(r.Notes, " "), size, r.Oshash, r.StashID}, "\t")
		if _, err := bw.WriteString(line + "\n"); err != nil {
			return err
		}
	}
	return bw.Flush()
}
