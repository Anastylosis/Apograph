package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Credentials are a server's resolved secrets.
type Credentials struct {
	APIKey   string
	Username string
	Password string
}

// Prompter asks the person at the terminal for a value. A nil Prompter
// means nobody can be asked: JSON output, or stdin is not a terminal.
type Prompter interface {
	Prompt(label string, secret bool) (string, error)
}

// ErrNoCredentials is returned when a credential is missing and there is no
// one to ask.
var ErrNoCredentials = errors.New("credentials missing")

// Credentials resolves each secret from its value, then its *_env variable,
// then its *_file.
func (s Server) Credentials() (Credentials, error) {
	key, err := secret("api_key", s.APIKey, s.APIKeyEnv, s.APIKeyFile)
	if err != nil {
		return Credentials{}, err
	}
	pw, err := secret("password", s.Password, s.PasswordEnv, s.PasswordFile)
	if err != nil {
		return Credentials{}, err
	}
	return Credentials{APIKey: key, Username: s.Username, Password: pw}, nil
}

// Complete asks for what the server kind cannot do without: Cove needs a
// login or a token, and a username needs its password. Stash may run
// without auth, so it is asked for a key only once it refuses (AskAPIKey).
func (c *Credentials) Complete(side, kind string, p Prompter) error {
	needLogin := kind == KindCove && c.APIKey == "" && c.Username == ""
	needPassword := c.Username != "" && c.Password == ""
	if !needLogin && !needPassword {
		return nil
	}
	if p == nil {
		return fmt.Errorf("%s server: %w: set username and password or api_key in the config", side, ErrNoCredentials)
	}
	var err error
	if needLogin {
		if c.Username, err = p.Prompt(side+" username", false); err != nil {
			return err
		}
	}
	c.Password, err = p.Prompt(side+" password", true)
	return err
}

// AskAPIKey asks for a key after the server refused the request.
func (c *Credentials) AskAPIKey(side string, p Prompter) error {
	if p == nil {
		return fmt.Errorf("%s server: %w: it asks for an api_key", side, ErrNoCredentials)
	}
	k, err := p.Prompt(side+" API key", true)
	c.APIKey = k
	return err
}

func secret(name, value, env, file string) (string, error) {
	if value != "" {
		return value, nil
	}
	if env != "" {
		if v := os.Getenv(env); v != "" {
			return v, nil
		}
	}
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("%s_file: %w", name, err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	return "", nil
}
