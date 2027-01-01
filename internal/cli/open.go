package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/Anastylosis/Apograph/internal/config"
	"github.com/Anastylosis/Apograph/internal/files"
	"github.com/Anastylosis/Apograph/internal/files/ssh"
	"github.com/Anastylosis/Apograph/internal/pathmap"
	"github.com/Anastylosis/Apograph/internal/server"
	"github.com/Anastylosis/Apograph/internal/server/cove"
	"github.com/Anastylosis/Apograph/internal/server/stash"
	"github.com/Anastylosis/shared/sshconn"
)

// prompter is nil when nobody can be asked: JSON output, or stdin is not a
// terminal.
func (g *globals) prompter() config.Prompter {
	if g.json || !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil
	}
	return ttyPrompter{}
}

type ttyPrompter struct{}

func (ttyPrompter) Prompt(label string, secret bool) (string, error) {
	fmt.Fprintf(os.Stderr, "%s: ", label)
	if secret {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.TrimSpace(line), err
}

// Unit tests put in-memory servers and local folders here.
var (
	dialServer = openServer
	dialFS     = openFS
)

func openServer(ctx context.Context, name string, s config.Server, p config.Prompter) (server.Server, error) {
	if s.URL == "" {
		return nil, fmt.Errorf("%s.server.url is not set", name)
	}
	cred, err := s.Credentials()
	if err != nil {
		return nil, fmt.Errorf("%s.server: %w", name, err)
	}
	if err := cred.Complete(name, p); err != nil {
		return nil, err
	}
	switch s.Kind {
	case config.KindCove:
		srv, err := cove.Open(ctx, cove.Options{URL: s.URL, APIToken: cred.APIKey, Username: cred.Username, Password: cred.Password})
		if errors.Is(err, cove.ErrUnauthorized) && cred.APIKey == "" && cred.Username == "" {
			if err := cred.AskLogin(name, p); err != nil {
				return nil, err
			}
			return opened(cove.Open(ctx, cove.Options{URL: s.URL, Username: cred.Username, Password: cred.Password}))
		}
		return opened(srv, err)
	case config.KindStash:
		srv, err := stash.Open(ctx, stash.Options{URL: s.URL, APIKey: cred.APIKey, Username: cred.Username, Password: cred.Password})
		if errors.Is(err, stash.ErrUnauthorized) && cred.APIKey == "" && cred.Username == "" {
			if err := cred.AskAPIKey(name, p); err != nil {
				return nil, err
			}
			return opened(stash.Open(ctx, stash.Options{URL: s.URL, APIKey: cred.APIKey}))
		}
		return opened(srv, err)
	}
	return nil, fmt.Errorf("%s.server.kind %q", name, s.Kind)
}

// opened keeps a nil *Server out of the interface, where it would not be nil.
func opened[S server.Server](s S, err error) (server.Server, error) {
	if err != nil {
		return nil, err
	}
	return s, nil
}

func openFS(ctx context.Context, s config.SSH) (files.FS, error) {
	h, err := ssh.Dial(ctx, sshconn.Config{
		Host: s.Host, Port: s.Port, User: s.User, KeyFile: s.Key,
		KnownHostsFile: s.KnownHosts, AcceptNewHostKey: s.AcceptNewHostKey,
	})
	if err != nil {
		return nil, err
	}
	return h, nil
}

// dialSide dials one side's server to read its library.
func dialSide(ctx context.Context, cfg *config.Config, side string, p config.Prompter) (server.Server, error) {
	if side == "source" {
		return dialServer(ctx, side, cfg.Source.Server, p)
	}
	paths, err := pathmap.New(cfg.Destination.Paths)
	if err != nil {
		return nil, fmt.Errorf("destination.paths: %w", err)
	}
	return dialDestination(ctx, cfg, paths, p)
}

// dialDestination dials the destination's server, which then leaves out
// what config.ignore names.
func dialDestination(ctx context.Context, cfg *config.Config, paths *pathmap.Map, p config.Prompter) (server.Server, error) {
	s, err := dialServer(ctx, "destination", cfg.Destination.Server, p)
	if err != nil {
		return nil, err
	}
	ig := server.Ignore{Tags: cfg.Ignore.Tags}
	if dirs := cfg.Ignore.Paths; len(dirs) > 0 {
		ig.Path = func(p string) bool {
			host := paths.ToHost(p)
			return slices.ContainsFunc(dirs, func(d string) bool {
				d = strings.TrimSuffix(path.Clean(d), "/")
				return host == d || strings.HasPrefix(host, d+"/")
			})
		}
	}
	return server.WithIgnore(s, ig), nil
}
