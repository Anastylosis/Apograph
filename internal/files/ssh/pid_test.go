package ssh

import "testing"

func TestPIDWriter(t *testing.T) {
	rp := &remotePID{}
	w := &pidWriter{rp: rp}
	for _, chunk := range []string{"motd line\napograph-pi", "d:4711\nhash  /a\n", "more\n"} {
		if _, err := w.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if rp.get() != "4711" || w.out.String() != "hash  /a\nmore\n" {
		t.Fatalf("pid %q, out %q", rp.get(), w.out.String())
	}
	if (&remotePID{}).set("12") {
		t.Fatal("took a bare number for the pid line")
	}
}
