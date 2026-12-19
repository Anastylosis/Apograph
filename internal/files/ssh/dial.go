// Package ssh is files.FS on a remote host over SFTP, plus running commands
// there (rsync, for copies between the hosts). Keys only: no passwords.
package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	xssh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Config is how to reach a host.
type Config struct {
	Host string
	Port int
	User string
	// KeyFile empty means the agent, then ~/.ssh/id_ed25519, id_ecdsa, id_rsa.
	KeyFile string
	// KnownHostsFile defaults to ~/.ssh/known_hosts.
	KnownHostsFile string
	// AcceptNewHostKey records an unknown host on first contact. A known
	// host whose key changed is always refused.
	AcceptNewHostKey bool
	Timeout          time.Duration
	KeepAlive        time.Duration
}

func authMethods(cfg Config) ([]xssh.AuthMethod, error) {
	var methods []xssh.AuthMethod
	signer := func(p string) (xssh.Signer, error) {
		buf, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		return xssh.ParsePrivateKey(buf)
	}
	if cfg.KeyFile != "" {
		s, err := signer(cfg.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("ssh key %s (encrypted keys go through ssh-agent): %w", cfg.KeyFile, err)
		}
		methods = append(methods, xssh.PublicKeys(s))
	}
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		if conn, err := net.Dial("unix", sock); err == nil {
			methods = append(methods, xssh.PublicKeysCallback(agent.NewClient(conn).Signers))
		}
	}
	if cfg.KeyFile == "" {
		if home, err := os.UserHomeDir(); err == nil {
			for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
				if s, err := signer(filepath.Join(home, ".ssh", name)); err == nil {
					methods = append(methods, xssh.PublicKeys(s))
				}
			}
		}
	}
	if len(methods) == 0 {
		return nil, errors.New("no SSH key: set ssh.key or run ssh-agent")
	}
	return methods, nil
}

func knownHosts(cfg Config) (xssh.HostKeyCallback, string, error) {
	kh := cfg.KnownHostsFile
	if kh == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, "", err
		}
		kh = filepath.Join(home, ".ssh", "known_hosts")
	}
	if _, err := os.Stat(kh); errors.Is(err, os.ErrNotExist) {
		if !cfg.AcceptNewHostKey {
			return nil, "", fmt.Errorf("%s does not exist: connect once with ssh, or set accept_new_host_key", kh)
		}
		if f, err := os.OpenFile(kh, os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_ = f.Close()
		}
	}
	verify, err := knownhosts.New(kh)
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", kh, err)
	}
	return verify, kh, nil
}

func trustPolicy(cfg Config, verify xssh.HostKeyCallback, kh string) xssh.HostKeyCallback {
	if !cfg.AcceptNewHostKey {
		return verify
	}
	return func(hostname string, remote net.Addr, key xssh.PublicKey) error {
		err := verify(hostname, remote, key)
		var ke *knownhosts.KeyError
		if errors.As(err, &ke) && len(ke.Want) == 0 {
			f, ferr := os.OpenFile(kh, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if ferr != nil {
				return fmt.Errorf("record new host key: %w", ferr)
			}
			defer func() { _ = f.Close() }()
			_, ferr = f.WriteString(knownhosts.Line([]string{hostname}, key) + "\n")
			return ferr
		}
		return err
	}
}

// hostKeyAlgorithms asks the server for the key types known_hosts already
// holds for it. x/crypto prefers ecdsa and rsa over the ed25519 line OpenSSH
// usually records, which would otherwise read as a changed key. The types
// come from the KeyError a throwaway probe key produces.
func hostKeyAlgorithms(verify xssh.HostKeyCallback, addr string, remote net.Addr) []string {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil
	}
	probe, err := xssh.NewPublicKey(pub)
	if err != nil {
		return nil
	}
	var ke *knownhosts.KeyError
	if !errors.As(verify(addr, remote, probe), &ke) {
		return nil
	}
	var algos []string
	for _, known := range ke.Want {
		if certAuthorityLine(known.Filename, known.Line) {
			return nil
		}
		for _, a := range algorithmsFor(known.Key.Type()) {
			if !slices.Contains(algos, a) {
				algos = append(algos, a)
			}
		}
	}
	return algos
}

func algorithmsFor(keyType string) []string {
	if keyType == xssh.KeyAlgoRSA {
		return []string{xssh.KeyAlgoRSASHA512, xssh.KeyAlgoRSASHA256, xssh.KeyAlgoRSA}
	}
	if slices.Contains(xssh.SupportedAlgorithms().HostKeys, keyType) ||
		slices.Contains(xssh.InsecureAlgorithms().HostKeys, keyType) {
		return []string{keyType}
	}
	return nil
}

func certAuthorityLine(file string, n int) bool {
	buf, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	lines := strings.Split(string(buf), "\n")
	return n >= 1 && n <= len(lines) && strings.HasPrefix(strings.TrimSpace(lines[n-1]), "@cert-authority")
}

func dial(ctx context.Context, cfg Config) (*xssh.Client, error) {
	if cfg.Host == "" || cfg.User == "" {
		return nil, errors.New("ssh: host and user are required")
	}
	if cfg.Port == 0 {
		cfg.Port = 22
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 15 * time.Second
	}
	auths, err := authMethods(cfg)
	if err != nil {
		return nil, err
	}
	verify, kh, err := knownHosts(cfg)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(cfg.Host, fmt.Sprint(cfg.Port))
	d := net.Dialer{Timeout: cfg.Timeout}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}
	// NewClientConn has no deadline of its own; a host that accepts and
	// then says nothing would hold the handshake forever.
	if err := raw.SetDeadline(time.Now().Add(cfg.Timeout)); err != nil {
		_ = raw.Close()
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	c, chans, reqs, err := xssh.NewClientConn(raw, addr, &xssh.ClientConfig{
		User:              cfg.User,
		Auth:              auths,
		HostKeyCallback:   trustPolicy(cfg, verify, kh),
		HostKeyAlgorithms: hostKeyAlgorithms(verify, addr, raw.RemoteAddr()),
		Timeout:           cfg.Timeout,
	})
	if err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("ssh handshake with %s: %w", addr, err)
	}
	if err := raw.SetDeadline(time.Time{}); err != nil {
		_ = c.Close()
		return nil, err
	}
	return xssh.NewClient(c, chans, reqs), nil
}
