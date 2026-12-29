package ssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func is(t *testing.T, s xssh.Signer, k ed25519.PrivateKey) bool {
	t.Helper()
	pub, err := xssh.NewPublicKey(k.Public())
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Equal(s.PublicKey().Marshal(), pub.Marshal())
}

func TestSignersPlainKeyThenAgent(t *testing.T) {
	mine, other := newKey(t), newKey(t)
	serveAgent(t, other)
	got, _, _, err := signers(Config{Timeout: time.Minute, KeyFile: writeKey(t, mine, "")})
	if err != nil || len(got) != 2 || !is(t, got[0], mine) || !is(t, got[1], other) {
		t.Fatalf("%d signers, %v", len(got), err)
	}
}

func TestSignersEncryptedKey(t *testing.T) {
	mine, other := newKey(t), newKey(t)
	file := writeKey(t, mine, "secret")

	serveAgent(t, other, mine)
	got, _, _, err := signers(Config{Timeout: time.Minute, KeyFile: file})
	if err != nil || len(got) != 2 || !is(t, got[0], mine) {
		t.Fatalf("the agent's copy of the key is not first: %d signers, %v", len(got), err)
	}

	serveAgent(t)
	if _, _, _, err := signers(Config{Timeout: time.Minute, KeyFile: file}); err == nil || !strings.Contains(err.Error(), "holds no keys") {
		t.Fatalf("empty agent: %v", err)
	}
	t.Setenv("SSH_AUTH_SOCK", "")
	if _, _, _, err := signers(Config{Timeout: time.Minute, KeyFile: file}); err == nil || !strings.Contains(err.Error(), "passphrase") {
		t.Fatalf("no agent: %v", err)
	}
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
		if _, err := Dial(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), usual+" has a passphrase and is not in ssh-agent (ssh-add "+usual+")") {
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

func TestSignersMissingKeyFile(t *testing.T) {
	serveAgent(t, newKey(t))
	if _, _, _, err := signers(Config{Timeout: time.Minute, KeyFile: filepath.Join(t.TempDir(), "typo")}); err == nil {
		t.Fatal("a missing key file must not be passed over")
	}
}

// An agent that takes the connection and then says nothing, and one that
// answers: neither keeps a connection.
func TestAgentConnectionsEnd(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "agent")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("no unix sockets here")
	}
	defer func() { _ = l.Close() }()
	ended := make(chan struct{})
	go func() {
		c, err := l.Accept()
		if err == nil {
			_, _ = io.Copy(io.Discard, c)
		}
		close(ended)
	}()
	t.Setenv("SSH_AUTH_SOCK", sock)
	if _, conn, err := agentSigners(20 * time.Millisecond); err == nil || conn != nil {
		t.Errorf("a silent agent: %v", err)
	}
	select {
	case <-ended:
	case <-time.After(time.Minute):
		t.Error("its connection stays open")
	}
}
