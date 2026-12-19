package pathmap

import "testing"

func TestMap(t *testing.T) {
	m, err := New(map[string]string{
		"/media":        "/pool/library",
		"/media/videos": "/fast/videos",
		"/data/":        "/share/main/Videos/",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ server, host string }{
		{"/media/photos/a.zip", "/pool/library/photos/a.zip"},
		{"/media/videos/S/2020/x.mp4", "/fast/videos/S/2020/x.mp4"},
		{"/media", "/pool/library"},
		{"/data/a b/c.mp4", "/share/main/Videos/a b/c.mp4"},
		{"/media2/x", "/media2/x"},
		{"/elsewhere/x", "/elsewhere/x"},
	} {
		if got := m.ToHost(c.server); got != c.host {
			t.Errorf("ToHost(%q) = %q, want %q", c.server, got, c.host)
		}
		if got := m.ToServer(c.host); got != c.server {
			t.Errorf("ToServer(%q) = %q, want %q", c.host, got, c.server)
		}
	}
}

func TestRoot(t *testing.T) {
	m, err := New(map[string]string{"/": "/mnt/nas"})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.ToHost("/a/b"); got != "/mnt/nas/a/b" {
		t.Fatal(got)
	}
}

func TestRelative(t *testing.T) {
	if _, err := New(map[string]string{"media": "/x"}); err == nil {
		t.Fatal("relative prefix accepted")
	}
}

func TestRootBack(t *testing.T) {
	m, _ := New(map[string]string{"/": "/mnt/nas"})
	if got := m.ToServer("/mnt/nas/a/b"); got != "/a/b" {
		t.Fatal(got)
	}
	if got := m.ToServer("/mnt/nas"); got != "/" {
		t.Fatal(got)
	}
}

func TestResolve(t *testing.T) {
	m, _ := New(map[string]string{"/media/": "/pool/library"})
	if pre, host, ok := m.Resolve("/media/videos/a.mp4"); !ok || pre != "/media" || host != "/pool/library/videos/a.mp4" {
		t.Fatal(pre, host, ok)
	}
	if _, _, ok := m.Resolve("/other/a.mp4"); ok {
		t.Fatal("unmapped path resolved")
	}
}
