package ssh

import (
	"bytes"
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
	got, _, err := signers(Config{KeyFile: writeKey(t, mine, "")})
	if err != nil || len(got) != 2 || !is(t, got[0], mine) || !is(t, got[1], other) {
		t.Fatalf("%d signers, %v", len(got), err)
	}
}

func TestSignersEncryptedKey(t *testing.T) {
	mine, other := newKey(t), newKey(t)
	file := writeKey(t, mine, "secret")

	serveAgent(t, other, mine)
	got, _, err := signers(Config{KeyFile: file})
	if err != nil || len(got) != 2 || !is(t, got[0], mine) {
		t.Fatalf("the agent's copy of the key is not first: %d signers, %v", len(got), err)
	}

	serveAgent(t)
	if _, _, err := signers(Config{KeyFile: file}); err == nil || !strings.Contains(err.Error(), "holds no keys") {
		t.Fatalf("empty agent: %v", err)
	}
	t.Setenv("SSH_AUTH_SOCK", "")
	if _, _, err := signers(Config{KeyFile: file}); err == nil || !strings.Contains(err.Error(), "passphrase") {
		t.Fatalf("no agent: %v", err)
	}
}

func TestSignersMissingKeyFile(t *testing.T) {
	serveAgent(t, newKey(t))
	if _, _, err := signers(Config{KeyFile: filepath.Join(t.TempDir(), "typo")}); err == nil {
		t.Fatal("a missing key file must not be passed over")
	}
}
