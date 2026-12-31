package ssh

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	xssh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/Anastylosis/Apograph/internal/files/fstest"
	"github.com/Anastylosis/shared/sshconn"
)

// testServer is an SSH server on loopback that serves this machine's files
// over SFTP and runs commands with sh, as a NAS would.
type testServer struct {
	addr   string
	client ed25519.PrivateKey
	keys   []xssh.Signer
	noSFTP bool
	// mute leaves keepalives unanswered, as a host that hangs does.
	mute atomic.Bool
	// silentSFTP never answers a request for SFTP; asked hears of each.
	silentSFTP bool
	asked      chan struct{}
	conn       atomic.Pointer[xssh.ServerConn]
}

func hostKeys(t *testing.T) (ed, ec xssh.Signer) {
	t.Helper()
	ed, err := xssh.NewSignerFromKey(newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if ec, err = xssh.NewSignerFromKey(k); err != nil {
		t.Fatal(err)
	}
	return ed, ec
}

func serve(t *testing.T, s *testServer) *testServer {
	t.Helper()
	t.Setenv("SSH_AUTH_SOCK", "")
	s.client = newKey(t)
	if s.keys == nil {
		ed, _ := hostKeys(t)
		s.keys = []xssh.Signer{ed}
	}
	want, err := xssh.NewPublicKey(s.client.Public())
	if err != nil {
		t.Fatal(err)
	}
	cfg := &xssh.ServerConfig{PublicKeyCallback: func(_ xssh.ConnMetadata, k xssh.PublicKey) (*xssh.Permissions, error) {
		if !bytes.Equal(k.Marshal(), want.Marshal()) {
			return nil, errors.New("unknown key")
		}
		return nil, nil
	}}
	for _, k := range s.keys {
		cfg.AddHostKey(k)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	s.addr = l.Addr().String()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.handle(c, cfg)
		}
	}()
	return s
}

func (s *testServer) handle(c net.Conn, cfg *xssh.ServerConfig) {
	conn, chans, reqs, err := xssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	s.conn.Store(conn)
	go func() {
		for r := range reqs {
			if r.WantReply && !s.mute.Load() {
				_ = r.Reply(false, nil)
			}
		}
	}()
	for nc := range chans {
		ch, reqs, err := nc.Accept()
		if err != nil {
			return
		}
		go s.session(ch, reqs)
	}
}

func (s *testServer) session(ch xssh.Channel, reqs <-chan *xssh.Request) {
	for r := range reqs {
		switch {
		case r.Type == "subsystem" && s.silentSFTP:
			s.asked <- struct{}{}
		case r.Type == "subsystem" && !s.noSFTP:
			_ = r.Reply(true, nil)
			srv, err := sftp.NewServer(ch)
			if err != nil {
				return
			}
			go func() { _ = srv.Serve(); _ = ch.Close() }()
		case r.Type == "exec":
			var cmd struct{ Line string }
			_ = xssh.Unmarshal(r.Payload, &cmd)
			_ = r.Reply(true, nil)
			go execute(ch, cmd.Line)
		case r.WantReply:
			// Signals go unanswered, as with many sshd.
			_ = r.Reply(false, nil)
		}
	}
}

func execute(ch xssh.Channel, line string) {
	cmd := exec.Command("sh", "-c", line)
	cmd.Stdout, cmd.Stderr = ch, ch.Stderr()
	in, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	go func() { _, _ = io.Copy(in, ch); _ = in.Close() }()
	var code uint32
	if err := cmd.Run(); err != nil {
		code = 255
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			code = uint32(exit.ExitCode())
		}
	}
	_, _ = ch.SendRequest("exit-status", false, xssh.Marshal(struct{ Code uint32 }{code}))
	_ = ch.Close()
}

// config reaches s; known are the host keys on record for it.
func (s *testServer) config(t *testing.T, known ...xssh.Signer) sshconn.Config {
	t.Helper()
	host, port, _ := net.SplitHostPort(s.addr)
	n, err := net.LookupPort("tcp", port)
	if err != nil {
		t.Fatal(err)
	}
	var lines strings.Builder
	for _, k := range known {
		lines.WriteString(knownhosts.Line([]string{s.addr}, k.PublicKey()) + "\n")
	}
	kh := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(kh, []byte(lines.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return sshconn.Config{Host: host, Port: n, User: "nas", KeyFile: writeKey(t, s.client, ""), KnownHostsFile: kh}
}

func open(t *testing.T, cfg sshconn.Config) *Host {
	t.Helper()
	h, err := Dial(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func needsShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the test's server is a POSIX host")
	}
}

func TestLocalConformance(t *testing.T) {
	needsShell(t)
	s := serve(t, &testServer{})
	h := open(t, s.config(t, s.keys...))
	if h.String() != "nas@127.0.0.1" {
		t.Errorf("label %q", h)
	}
	root := t.TempDir()
	fstest.Run(t, h, root)

	ctx := context.Background()
	a, err := h.FilesystemID(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := h.FilesystemID(ctx, filepath.Join(root, "a")); err != nil || a != b {
		t.Errorf("one filesystem has ids %d and %d, %v", a, b, err)
	}
	// A file shorter than asked is a changed file, not a lost connection.
	if _, err := h.ReadAt(ctx, filepath.Join(root, "a", "one.txt"), 0, 100); err == nil || errors.Is(err, ErrDown) || !strings.Contains(err.Error(), "shorter") {
		t.Errorf("short file: %v", err)
	}
	// Nor is a file where a folder should be.
	if err := h.MkdirAll(ctx, filepath.Join(root, "a", "one.txt")); err == nil || errors.Is(err, ErrDown) {
		t.Errorf("a file in the way: %v", err)
	}
	if _, err := h.Stat(ctx, root); err != nil {
		t.Errorf("after a short read: %v", err)
	}
}

func TestLocalCommands(t *testing.T) {
	needsShell(t)
	s := serve(t, &testServer{})
	h := open(t, s.config(t, s.keys...))
	checkStream(t, h)
	checkCancelKills(t, h, "-A")
	if out, err := h.Run(context.Background(), "sh", "-c", "echo part; echo why >&2; exit 4"); err == nil ||
		string(out) != "part\n" || !strings.Contains(err.Error(), "why") {
		t.Fatalf("a failed command: %q %v", out, err)
	}
}

// Once the connection is gone every call says so, and changes nothing.
func checkDown(t *testing.T, h *Host) {
	t.Helper()
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "x")
	_, stat := h.Stat(ctx, p)
	_, list := h.ReadDir(ctx, p)
	_, at := h.ReadAt(ctx, p, 0, 1)
	_, read := h.ReadFile(ctx, p)
	_, free := h.FreeSpace(ctx, p)
	_, id := h.FilesystemID(ctx, p)
	_, run := h.Run(ctx, "true")
	for name, err := range map[string]error{
		"stat": stat, "readdir": list, "readat": at, "readfile": read, "free": free, "fsid": id, "run": run,
		"mkdir": h.MkdirAll(ctx, p), "link": h.Link(ctx, p, p+"2"), "remove": h.Remove(ctx, p),
		"write": h.WriteFile(ctx, p, nil), "stream": h.Stream(ctx, nil, nil, "true"),
	} {
		if !errors.Is(err, ErrDown) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestConnectionLost(t *testing.T) {
	s := serve(t, &testServer{})
	h := open(t, s.config(t, s.keys...))
	_ = s.conn.Load().Close()
	_ = h.conn.Client().Wait()
	if _, err := h.Stat(context.Background(), "/"); !errors.Is(err, ErrDown) {
		t.Fatalf("the first call after the loss: %v", err)
	}
	checkDown(t, h)
}

func TestKeepaliveUnanswered(t *testing.T) {
	s := serve(t, &testServer{})
	cfg := s.config(t, s.keys...)
	cfg.KeepAlive = 50 * time.Millisecond
	h := open(t, cfg)
	time.Sleep(200 * time.Millisecond)
	if _, err := h.Stat(context.Background(), "."); err != nil {
		t.Fatalf("an answering host: %v", err)
	}
	s.mute.Store(true)
	for end := time.Now().Add(10 * time.Second); h.conn.Ready(context.Background()) == nil; {
		if time.Now().After(end) {
			t.Fatal("a silent host was never given up")
		}
		time.Sleep(10 * time.Millisecond)
	}
	checkDown(t, h)
}

// A host that takes the login and then says nothing more.
func TestDialSilentSFTP(t *testing.T) {
	s := serve(t, &testServer{silentSFTP: true, asked: make(chan struct{}, 2)})
	cfg := s.config(t, s.keys...)
	cfg.Timeout = 2 * time.Second
	if h, err := Dial(context.Background(), cfg); err == nil {
		t.Fatalf("it dialled %v", h)
	}
	for len(s.asked) > 0 {
		<-s.asked
	}
	ctx, cancel := context.WithCancel(context.Background())
	cfg.Timeout = time.Hour
	go func() { <-s.asked; cancel() }()
	if h, err := Dial(ctx, cfg); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v, %v", h, err)
	}
}

func TestHostKeys(t *testing.T) {
	ed, ec := hostKeys(t)
	other, _ := hostKeys(t)
	s := serve(t, &testServer{keys: []xssh.Signer{ec, ed}})
	ctx := context.Background()

	// Only the ed25519 key is on record, though the server also has an
	// ecdsa one, which x/crypto would ask for first.
	open(t, s.config(t, ed))

	cfg := s.config(t)
	if _, err := Dial(ctx, cfg); err == nil || !strings.Contains(err.Error(), "accept_new_host_key") {
		t.Fatalf("an unknown host: %v", err)
	}
	cfg.AcceptNewHostKey = true
	open(t, cfg)
	cfg.AcceptNewHostKey = false
	open(t, cfg)

	cfg = s.config(t, other)
	cfg.AcceptNewHostKey = true
	if _, err := Dial(ctx, cfg); err == nil || strings.Contains(err.Error(), "accept_new_host_key") {
		t.Fatalf("a changed host key: %v", err)
	}

	cfg = s.config(t)
	cfg.KnownHostsFile = filepath.Join(t.TempDir(), "none")
	if _, err := Dial(ctx, cfg); err == nil || !strings.Contains(err.Error(), "accept_new_host_key") {
		t.Fatalf("no known_hosts: %v", err)
	}
	cfg.AcceptNewHostKey = true
	open(t, cfg)
	if b, err := os.ReadFile(cfg.KnownHostsFile); err != nil || !strings.Contains(string(b), "127.0.0.1") {
		t.Fatalf("the new host is not on record: %q %v", b, err)
	}
	if err := os.WriteFile(cfg.KnownHostsFile, []byte("not a known_hosts line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Dial(ctx, cfg); err == nil || !strings.Contains(err.Error(), "known_hosts: ") {
		t.Fatalf("a broken known_hosts: %v", err)
	}
}

func TestDialRefused(t *testing.T) {
	s := serve(t, &testServer{})
	ctx := context.Background()
	good := s.config(t, s.keys...)
	for name, tc := range map[string]struct {
		change func(*sshconn.Config)
		want   string
	}{
		"no user":     {func(c *sshconn.Config) { c.User = "" }, "required"},
		"another key": {func(c *sshconn.Config) { c.KeyFile = writeKey(t, newKey(t), "") }, "authorized_keys"},
		"no such key": {func(c *sshconn.Config) { c.KeyFile = filepath.Join(t.TempDir(), "none") }, "ssh.key: "},
	} {
		cfg := good
		tc.change(&cfg)
		if _, err := Dial(ctx, cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	silent := (&testServer{addr: l.Addr().String(), client: s.client}).config(t, s.keys...)
	silent.Timeout = 200 * time.Millisecond
	if _, err := Dial(ctx, silent); err == nil || !strings.Contains(strings.ToLower(err.Error()), "handshake") {
		t.Errorf("a host that says nothing: %v", err)
	}
	_ = l.Close()
	if _, err := Dial(ctx, silent); err == nil || !strings.Contains(err.Error(), "connect to") {
		t.Errorf("nothing listening: %v", err)
	}

	bare := serve(t, &testServer{noSFTP: true})
	if _, err := Dial(ctx, bare.config(t, bare.keys...)); err == nil || !strings.Contains(err.Error(), "sftp subsystem") {
		t.Errorf("no sftp: %v", err)
	}
}
