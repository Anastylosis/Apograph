// Package ssh is files.FS on a remote host over SFTP, plus running commands
// there (rsync, for copies between the hosts). Keys only: no passwords.
package ssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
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
	// KeyFile is tried first, then the agent's keys; one with a passphrase is
	// used through the agent. Empty means the agent, then ~/.ssh/id_ed25519,
	// id_ecdsa, id_rsa.
	KeyFile string
	// KnownHostsFile defaults to ~/.ssh/known_hosts.
	KnownHostsFile string
	// AcceptNewHostKey records an unknown host on first contact. A known
	// host whose key changed is always refused.
	AcceptNewHostKey bool
	Timeout          time.Duration
	KeepAlive        time.Duration
}

// signers are the keys to log in with, in order. They go into one auth
// method: x/crypto tries each method once, so a key in a second "publickey"
// method would never be offered. lacking are key files with a passphrase
// that the agent does not hold: without them a login may be refused.
// The agent is used through agentConn, which the caller closes when it is
// logged in; nil without an agent.
func signers(cfg Config) (keys []xssh.Signer, lacking []string, agentConn io.Closer, err error) {
	held, agentConn, agentErr := agentSigners(cfg.Timeout)
	defer func() {
		if err != nil && agentConn != nil {
			_ = agentConn.Close()
			agentConn = nil
		}
	}()
	add := func(p string) error {
		buf, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s, err := xssh.ParsePrivateKey(buf)
		var encrypted *xssh.PassphraseMissingError
		if errors.As(err, &encrypted) {
			pub := publicKey(p, encrypted.PublicKey)
			held = keyFirst(held, pub)
			if len(held) == 0 || pub != nil && !bytes.Equal(held[0].PublicKey().Marshal(), pub.Marshal()) {
				lacking = append(lacking, p)
			}
			return nil
		}
		if err == nil {
			keys = append(keys, s)
		}
		return err
	}
	if cfg.KeyFile != "" {
		if err := add(cfg.KeyFile); err != nil {
			return nil, nil, agentConn, fmt.Errorf("ssh key %s: %w", cfg.KeyFile, err)
		}
		keys = append(keys, held...)
	} else {
		if home, err := os.UserHomeDir(); err == nil {
			// Backwards, so that the agent's copy of the first ends up first.
			for _, name := range []string{"id_rsa", "id_ecdsa", "id_ed25519"} {
				_ = add(filepath.Join(home, ".ssh", name))
			}
		}
		slices.Reverse(keys)
		slices.Reverse(lacking)
		keys = append(slices.Clone(held), keys...)
	}
	if len(keys) > 0 {
		return keys, lacking, agentConn, nil
	}
	if len(lacking) > 0 {
		if agentErr == nil {
			agentErr = errors.New("ssh-agent holds no keys")
		}
		return nil, lacking, agentConn, fmt.Errorf("%s: %w", notInAgent(lacking), agentErr)
	}
	return nil, nil, agentConn, errors.New("no SSH key: set ssh.key or run ssh-agent")
}

// publicKey is the public half of the key file at p: what the file says, or
// the .pub beside it. nil when neither tells.
func publicKey(p string, said xssh.PublicKey) xssh.PublicKey {
	if said != nil {
		return said
	}
	buf, err := os.ReadFile(p + ".pub")
	if err != nil {
		return nil
	}
	pub, _, _, _, err := xssh.ParseAuthorizedKey(buf)
	if err != nil {
		return nil
	}
	return pub
}

// notInAgent says what to do about keys the agent lacks.
func notInAgent(lacking []string) string {
	if len(lacking) == 1 {
		return fmt.Sprintf("the key %s has a passphrase and is not in ssh-agent (ssh-add %s)", lacking[0], lacking[0])
	}
	return fmt.Sprintf("the keys %s have a passphrase and are not in ssh-agent (ssh-add the one the host knows)", strings.Join(lacking, ", "))
}

// refused explains a failed handshake: most often a login with the wrong
// keys, which x/crypto words as a list of methods. A host that has seen too
// many bad logins may also just hang up.
func refused(addr string, lacking []string, err error) error {
	auth := strings.Contains(err.Error(), "unable to authenticate")
	switch {
	case len(lacking) > 0 && (auth || errors.Is(err, io.EOF)):
		return fmt.Errorf("%s refused the login: %s: %w", addr, notInAgent(lacking), err)
	case auth:
		return fmt.Errorf("%s refused every key offered; is the public key in authorized_keys there? ssh handshake: %w", addr, err)
	}
	return fmt.Errorf("ssh handshake with %s: %w", addr, err)
}

// agentSigners are the agent's keys, which sign through the connection. An
// agent that does not answer within limit is given up.
func agentSigners(limit time.Duration) ([]xssh.Signer, io.Closer, error) {
	sock := os.Getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return nil, nil, errors.New("no ssh-agent is running (SSH_AUTH_SOCK is not set)")
	}
	conn, err := net.DialTimeout("unix", sock, limit)
	if err != nil {
		return nil, nil, fmt.Errorf("ssh-agent: %w", err)
	}
	if err := conn.SetDeadline(time.Now().Add(limit)); err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("ssh-agent: %w", err)
	}
	keys, err := agent.NewClient(conn).Signers()
	if err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("ssh-agent: %w", err)
	}
	return keys, conn, nil
}

// keyFirst puts the signer for pub first: a server gives up after a few
// keys. pub is nil when the key file does not say.
func keyFirst(held []xssh.Signer, pub xssh.PublicKey) []xssh.Signer {
	if pub == nil {
		return held
	}
	want := pub.Marshal()
	slices.SortStableFunc(held, func(a, b xssh.Signer) int {
		is := func(s xssh.Signer) int {
			if bytes.Equal(s.PublicKey().Marshal(), want) {
				return 0
			}
			return 1
		}
		return is(a) - is(b)
	})
	return held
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

const dialTimeout = 15 * time.Second

func dial(ctx context.Context, cfg Config) (*xssh.Client, error) {
	if cfg.Host == "" || cfg.User == "" {
		return nil, errors.New("ssh: host and user are required")
	}
	if cfg.Port == 0 {
		cfg.Port = 22
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = dialTimeout
	}
	keys, lacking, agentConn, err := signers(cfg)
	if err != nil {
		return nil, err
	}
	if agentConn != nil {
		defer func() { _ = agentConn.Close() }()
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
		Auth:              []xssh.AuthMethod{xssh.PublicKeys(keys...)},
		HostKeyCallback:   trustPolicy(cfg, verify, kh),
		HostKeyAlgorithms: hostKeyAlgorithms(verify, addr, raw.RemoteAddr()),
		Timeout:           cfg.Timeout,
	})
	if err != nil {
		_ = raw.Close()
		return nil, refused(addr, lacking, err)
	}
	if err := raw.SetDeadline(time.Time{}); err != nil {
		_ = c.Close()
		return nil, err
	}
	return xssh.NewClient(c, chans, reqs), nil
}
