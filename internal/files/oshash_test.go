package files

import "testing"

func TestOshashBytes(t *testing.T) {
	const chunk = 64 * 1024
	// 128 KiB of zeros is the size alone.
	if got := OshashBytes(make([]byte, 2*chunk)); got != "0000000000020000" {
		t.Fatal(got)
	}
	b := make([]byte, 3*chunk)
	b[0], b[len(b)-8] = 1, 2
	if got := OshashBytes(b); got != "0000000000030003" {
		t.Fatal(got)
	}
	// Under 64 KiB Stash reads a multiple of 8 bytes from each end: of 1001
	// bytes the tail starts at the second.
	b = make([]byte, 1001)
	b[1] = 1
	if got := OshashBytes(b); got != "00000000000004ea" {
		t.Fatal(got)
	}
	if got := OshashBytes(make([]byte, 8)); got != "" {
		t.Fatalf("8 bytes: %q", got)
	}
}
