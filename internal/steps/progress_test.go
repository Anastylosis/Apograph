package steps

import (
	"bytes"
	"testing"
	"time"
)

func TestProgress(t *testing.T) {
	q := quiet
	t.Cleanup(func() { quiet = q })
	quiet = time.Hour
	var b bytes.Buffer
	step := Progress(&b, "looking", 2)
	step()
	if b.Len() != 0 {
		t.Fatalf("a quick step says %q", b.String())
	}
	quiet = 0
	step()
	if b.String() != "looking: 2/2\n" {
		t.Fatalf("%q", b.String())
	}
	Progress(nil, "nowhere", 1)()
}
