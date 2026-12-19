package files

import "testing"

// Known value: 128 KiB of zeros is the size alone.
func TestOshashBytes(t *testing.T) {
	if got := OshashBytes(make([]byte, 2*oshashChunk)); got != "0000000000020000" {
		t.Fatal(got)
	}
	b := make([]byte, 3*oshashChunk)
	b[0], b[len(b)-8] = 1, 2
	if got := OshashBytes(b); got != "0000000000030003" {
		t.Fatal(got)
	}
}
