package cli

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"sync"
	"time"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/cove"
	"github.com/Anastylosis/Apograph/internal/server/stash"
)

// logins keeps what a username and password gave, for each side. Every login
// is a new session on the server, and Cove locks an account after a few that
// it refuses.
type logins struct {
	key []byte
	mu  sync.Mutex
	was map[string]login
}

type login struct {
	with string // a fingerprint of the credentials
	srv  server.Server
	err  error
	till time.Time
}

// refusedFor is how long a refused password is not tried again.
var refusedFor = 15 * time.Minute

func (l *logins) open(ctx context.Context, cfg *config.Config, side string) (server.Server, error) {
	s := cfg.Source.Server
	if side == "destination" {
		s = cfg.Destination.Server
	}
	cred, err := s.Credentials()
	if err != nil || cred.Username == "" {
		return dialSide(ctx, cfg, side, nil)
	}
	h := hmac.New(sha256.New, l.key)
	h.Write([]byte(cred.Username + "\x00" + cred.Password + "\x00" + cred.APIKey))
	with := string(h.Sum(nil))
	l.mu.Lock()
	was := l.was[side]
	l.mu.Unlock()
	if was.with == with {
		if was.err != nil && time.Now().Before(was.till) {
			return nil, was.err
		}
		if was.srv != nil {
			if _, err := was.srv.Info(ctx); err == nil {
				return was.srv, nil
			}
		}
	}
	now := login{with: with}
	now.srv, err = dialSide(ctx, cfg, side, nil)
	if errors.Is(err, cove.ErrUnauthorized) || errors.Is(err, stash.ErrUnauthorized) {
		now.err, now.till = err, time.Now().Add(refusedFor)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.was == nil {
		l.was = map[string]login{}
	}
	l.was[side] = now
	return now.srv, err
}
