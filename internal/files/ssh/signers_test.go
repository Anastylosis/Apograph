package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	xssh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func writeKey(t *testing.T, k ed25519.PrivateKey, passphrase string) string {
	t.Helper()
	var block *pem.Block
	var err error
	if passphrase == "" {
		block, err = xssh.MarshalPrivateKey(k, "")
	} else {
		block, err = xssh.MarshalPrivateKeyWithPassphrase(k, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(p, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// serveAgent runs an ssh-agent holding keys and points SSH_AUTH_SOCK at it.
func serveAgent(t *testing.T, keys ...ed25519.PrivateKey) {
	t.Helper()
	ring := agent.NewKeyring()
	for _, k := range keys {
		if err := ring.Add(agent.AddedKey{PrivateKey: k}); err != nil {
			t.Fatal(err)
		}
	}
	sock := filepath.Join(t.TempDir(), "agent")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { _ = agent.ServeAgent(ring, c) }()
		}
	}()
	t.Setenv("SSH_AUTH_SOCK", sock)
}

// The agent lost the key and holds another: the error names the key.
func TestDialKeyNotInAgent(t *testing.T) {
	needsShell(t)
	s := serve(t, &testServer{})
	cfg := s.config(t, s.keys...)
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	encrypted, err := os.ReadFile(writeKey(t, s.client, "secret"))
	if err != nil {
		t.Fatal(err)
	}
	usual := filepath.Join(home, ".ssh", "id_ed25519")
	if err := os.WriteFile(usual, encrypted, 0o600); err != nil {
		t.Fatal(err)
	}
	serveAgent(t, newKey(t))
	// Named in the config, or one of ssh's usual keys.
	for _, key := range []string{usual, ""} {
		cfg.KeyFile = key
		if _, err := Dial(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "(ssh-add "+usual+")") {
			t.Errorf("key %q: %v", key, err)
		}
	}
	serveAgent(t, newKey(t), s.client)
	for _, key := range []string{usual, ""} {
		cfg.KeyFile = key
		h, err := Dial(context.Background(), cfg)
		if err != nil {
			t.Fatalf("key %q: %v", key, err)
		}
		_ = h.Close()
	}
	// A key that needs no agent is just not known there.
	serveAgent(t)
	cfg.KeyFile = writeKey(t, newKey(t), "")
	if _, err := Dial(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "authorized_keys") {
		t.Errorf("an unknown key: %v", err)
	}
}
