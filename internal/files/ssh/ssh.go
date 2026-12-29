package ssh

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	xssh "golang.org/x/crypto/ssh"

	"github.com/Anastylosis/Apograph/internal/files"
)

// ErrDown means the connection is gone. It is sticky: nothing reconnects
// mid-run, so a caller stops before it changes anything else.
var ErrDown = errors.New("ssh: connection is down")

// Host is one SSH connection with an SFTP session on it.
type Host struct {
	conn  *xssh.Client
	sftp  *sftp.Client
	label string

	mu      sync.Mutex
	downErr error

	closing   chan struct{}
	closeOnce sync.Once
	kaDone    chan struct{}
}

var _ files.FS = (*Host)(nil)

// Dial connects and opens SFTP.
func Dial(ctx context.Context, cfg Config) (*Host, error) {
	conn, err := dial(ctx, cfg)
	if err != nil {
		return nil, err
	}
	// Starting SFTP has no deadline either: a host that stops answering here
	// would hold the caller forever.
	limit := cfg.Timeout
	if limit == 0 {
		limit = dialTimeout
	}
	sctx, cancel := context.WithTimeoutCause(ctx, limit, fmt.Errorf("no answer within %s", limit))
	defer cancel()
	stop := context.AfterFunc(sctx, func() { _ = conn.Close() })
	sc, err := sftp.NewClient(conn)
	if !stop() && err == nil {
		err = context.Cause(sctx)
		_ = sc.Close()
	} else if err != nil && sctx.Err() != nil {
		err = context.Cause(sctx)
	}
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("start sftp on %s (is the sftp subsystem enabled?): %w", cfg.Host, err)
	}
	h := &Host{
		conn: conn, sftp: sc, label: cfg.User + "@" + cfg.Host,
		closing: make(chan struct{}), kaDone: make(chan struct{}),
	}
	ka := cfg.KeepAlive
	if ka == 0 {
		ka = 30 * time.Second
	}
	go h.keepalive(ka)
	return h, nil
}

func (h *Host) String() string { return h.label }

func (h *Host) keepalive(every time.Duration) {
	defer close(h.kaDone)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-h.closing:
			return
		case <-t.C:
		}
		replied := make(chan error, 1)
		go func() {
			_, _, err := h.conn.SendRequest("keepalive@openssh.com", true, nil)
			replied <- err
		}()
		var err error
		select {
		case err = <-replied:
		case <-time.After(every):
			err = fmt.Errorf("no keepalive reply within %s", every)
		case <-h.closing:
			return
		}
		if err != nil {
			h.markDown(err)
			_ = h.conn.Close()
			return
		}
	}
}

func (h *Host) markDown(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.downErr == nil {
		h.downErr = err
	}
}

func (h *Host) ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.downErr != nil {
		return fmt.Errorf("%w: %s: %w", ErrDown, h.label, h.downErr)
	}
	return nil
}

// wrap maps per-path errors to the files sentinels and a dead connection
// to ErrDown.
func (h *Host) wrap(op, p string, err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("%s %s: %w", op, p, files.ErrNotExist)
	case errors.Is(err, os.ErrExist):
		return fmt.Errorf("%s %s: %w", op, p, files.ErrExist)
	case connectionLost(err):
		h.markDown(err)
		return fmt.Errorf("%w: %s: %w", ErrDown, h.label, err)
	}
	return fmt.Errorf("%s %s: %w", op, p, err)
}

func connectionLost(err error) bool {
	if errors.Is(err, sftp.ErrSSHFxConnectionLost) || errors.Is(err, sftp.ErrSSHFxNoConnection) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne)
}

func info(fi os.FileInfo) files.Info {
	return files.Info{Name: fi.Name(), Size: fi.Size(), IsDir: fi.IsDir(), ModTime: fi.ModTime(), Link: fi.Mode()&os.ModeSymlink != 0}
}

func (h *Host) Stat(ctx context.Context, p string) (files.Info, error) {
	if err := h.ready(ctx); err != nil {
		return files.Info{}, err
	}
	fi, err := h.sftp.Stat(p)
	if err != nil {
		return files.Info{}, h.wrap("stat", p, err)
	}
	return info(fi), nil
}

func (h *Host) ReadDir(ctx context.Context, dir string) ([]files.Info, error) {
	if err := h.ready(ctx); err != nil {
		return nil, err
	}
	fis, err := h.sftp.ReadDir(dir)
	if err != nil {
		return nil, h.wrap("list", dir, err)
	}
	out := make([]files.Info, len(fis))
	for i, fi := range fis {
		out[i] = info(fi)
	}
	return out, nil
}

func (h *Host) MkdirAll(ctx context.Context, dir string) error {
	if err := h.ready(ctx); err != nil {
		return err
	}
	return h.wrap("mkdir", dir, h.sftp.MkdirAll(dir))
}

// Link uses OpenSSH's hardlink extension. SFTP reports a taken target as a
// plain failure, so the target is checked to tell the two apart.
func (h *Host) Link(ctx context.Context, oldPath, newPath string) error {
	if err := h.ready(ctx); err != nil {
		return err
	}
	if _, err := h.sftp.Lstat(newPath); err == nil {
		return fmt.Errorf("link %s: %w", newPath, files.ErrExist)
	}
	if err := h.sftp.Link(oldPath, newPath); err != nil {
		if _, serr := h.sftp.Lstat(newPath); serr == nil {
			return fmt.Errorf("link %s: %w", newPath, files.ErrExist)
		}
		if _, serr := h.sftp.Lstat(oldPath); errors.Is(serr, os.ErrNotExist) {
			return h.wrap("link", oldPath, serr)
		}
		return h.wrap("link", newPath, err)
	}
	return nil
}

func (h *Host) Remove(ctx context.Context, p string) error {
	if err := h.ready(ctx); err != nil {
		return err
	}
	return h.wrap("remove", p, h.sftp.Remove(p))
}

func (h *Host) ReadAt(ctx context.Context, p string, off int64, n int) ([]byte, error) {
	if err := h.ready(ctx); err != nil {
		return nil, err
	}
	f, err := h.sftp.Open(p)
	if err != nil {
		return nil, h.wrap("open", p, err)
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, n)
	got, err := f.ReadAt(buf, off)
	if err != nil && errors.Is(err, io.EOF) && got != n {
		// The file is shorter than asked: changed since it was looked at,
		// not a lost connection.
		return nil, fmt.Errorf("read %s: %d of %d bytes at %d: file shorter than expected", p, got, n, off)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, h.wrap("read", p, err)
	}
	return buf, nil
}

func (h *Host) ReadFile(ctx context.Context, p string) ([]byte, error) {
	if err := h.ready(ctx); err != nil {
		return nil, err
	}
	f, err := h.sftp.Open(p)
	if err != nil {
		return nil, h.wrap("open", p, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(f)
	return b, h.wrap("read", p, err)
}

func (h *Host) WriteFile(ctx context.Context, p string, data []byte) error {
	if err := h.ready(ctx); err != nil {
		return err
	}
	if _, err := h.sftp.Lstat(p); err == nil {
		return fmt.Errorf("create %s: %w", p, files.ErrExist)
	}
	f, err := h.sftp.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return h.wrap("create", p, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return h.wrap("write", p, err)
	}
	return h.wrap("write", p, f.Close())
}

func (h *Host) FreeSpace(ctx context.Context, p string) (int64, error) {
	if err := h.ready(ctx); err != nil {
		return 0, err
	}
	st, err := h.sftp.StatVFS(p)
	if err != nil {
		return 0, h.wrap("statvfs", p, err)
	}
	return int64(st.Bavail * st.Frsize), nil
}

func (h *Host) FilesystemID(ctx context.Context, p string) (uint64, error) {
	if err := h.ready(ctx); err != nil {
		return 0, err
	}
	st, err := h.sftp.StatVFS(p)
	if err != nil {
		return 0, h.wrap("statvfs", p, err)
	}
	return st.Fsid, nil
}

// Run runs argv on the host and returns its stdout. Every argument is
// quoted for the remote shell.
func (h *Host) Run(ctx context.Context, argv ...string) ([]byte, error) {
	if err := h.ready(ctx); err != nil {
		return nil, err
	}
	sess, err := h.conn.NewSession()
	if err != nil {
		return nil, h.wrap("session", h.label, err)
	}
	defer func() { _ = sess.Close() }()
	var errb bytes.Buffer
	rp := &remotePID{}
	out := &pidWriter{rp: rp}
	sess.Stdout, sess.Stderr = out, &errb
	stop := context.AfterFunc(ctx, func() { h.kill(sess, rp) })
	defer stop()
	err = sess.Run(withPID(argv))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return out.out.Bytes(), fmt.Errorf("%s: %s: %w: %s", h.label, argv[0], err, strings.TrimSpace(errb.String()))
	}
	return out.out.Bytes(), nil
}

// Stream runs argv on the host with stdin, calling line for each line it
// writes to stdout as it comes. Every argument is quoted for the remote shell.
func (h *Host) Stream(ctx context.Context, stdin io.Reader, line func(string), argv ...string) error {
	if err := h.ready(ctx); err != nil {
		return err
	}
	sess, err := h.conn.NewSession()
	if err != nil {
		return h.wrap("session", h.label, err)
	}
	defer func() { _ = sess.Close() }()
	var errb bytes.Buffer
	sess.Stdin, sess.Stderr = stdin, &errb
	out, err := sess.StdoutPipe()
	if err != nil {
		return err
	}
	rp := &remotePID{}
	stop := context.AfterFunc(ctx, func() { h.kill(sess, rp) })
	defer stop()
	if err := sess.Start(withPID(argv)); err != nil {
		return h.wrap("start", argv[0], err)
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	started := false
	for sc.Scan() {
		if !started {
			// Whatever the login shell printed before the pid is not ours.
			started = rp.set(sc.Text())
			continue
		}
		if line != nil {
			line(sc.Text())
		}
	}
	scanErr := sc.Err()
	// Whatever is left must be read, or the command blocks on its output.
	_, _ = io.Copy(io.Discard, out)
	if err := sess.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var exit *xssh.ExitError
		if !errors.As(err, &exit) {
			// No exit status: the connection went.
			return h.wrap(argv[0], h.label, err)
		}
		return fmt.Errorf("%s: %s: %w: %s", h.label, argv[0], err, strings.TrimSpace(errb.String()))
	}
	if scanErr != nil {
		return fmt.Errorf("%s: %s: reading its output: %w", h.label, argv[0], scanErr)
	}
	return nil
}

// withPID has the remote shell print its pid, then become the command, so
// the command can be killed by pid: many sshd ignore a signal request.
func withPID(argv []string) string { return "echo " + pidPrefix + "$$; exec " + Quote(argv...) }

const pidPrefix = "apograph-pid:"

// remotePID is the pid of a command started through withPID.
type remotePID struct {
	mu  sync.Mutex
	pid string
}

// set takes the pid from the line withPID printed, and reports whether line
// was it.
func (r *remotePID) set(line string) bool {
	pid, ok := strings.CutPrefix(strings.TrimSpace(line), pidPrefix)
	if !ok || pid == "" || strings.Trim(pid, "0123456789") != "" {
		return false
	}
	r.mu.Lock()
	r.pid = pid
	r.mu.Unlock()
	return true
}

func (r *remotePID) get() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pid
}

// pidWriter takes a command's stdout as it comes: the pid line, and what
// came before it, go to rp; the rest is kept.
type pidWriter struct {
	rp      *remotePID
	head    []byte
	started bool
	out     bytes.Buffer
}

func (w *pidWriter) Write(p []byte) (int, error) {
	if w.started {
		return w.out.Write(p)
	}
	w.head = append(w.head, p...)
	for {
		line, rest, ok := bytes.Cut(w.head, []byte("\n"))
		if !ok {
			return len(p), nil
		}
		w.head = rest
		if w.rp.set(string(line)) {
			w.started = true
			w.out.Write(rest)
			w.head = nil
			return len(p), nil
		}
	}
}

// kill stops a command whose context ended: a signal request, a kill by pid
// over a second session, then the session closed.
func (h *Host) kill(sess *xssh.Session, rp *remotePID) {
	_ = sess.Signal(xssh.SIGTERM)
	if pid := rp.get(); pid != "" {
		if k, err := h.conn.NewSession(); err == nil {
			done := make(chan struct{})
			go func() {
				_ = k.Run("kill -TERM " + pid + " 2>/dev/null")
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
			_ = k.Close()
		}
	}
	_ = sess.Close()
}

// Quote joins argv into a POSIX shell command line.
func Quote(argv ...string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		if a != "" && strings.Trim(a, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./=:@,+") == "" {
			q[i] = a
			continue
		}
		q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(q, " ")
}

func (h *Host) Close() error {
	h.closeOnce.Do(func() { close(h.closing) })
	ended := make(chan error, 1)
	go func() { ended <- h.sftp.Close() }()
	var first error
	select {
	case first = <-ended:
	case <-time.After(5 * time.Second):
	}
	if err := h.conn.Close(); err != nil && first == nil && !errors.Is(err, net.ErrClosed) {
		first = err
	}
	<-h.kaDone
	return first
}
