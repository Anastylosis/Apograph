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

// Complete asks for the password a username lacks. Both servers can run
// without auth, so nothing else is asked for until one refuses (AskAPIKey,
// AskLogin).
func (c *Credentials) Complete(side string, p Prompter) error {
	if c.Username == "" || c.Password != "" {
		return nil
	}
	return c.askPassword(side, p)
}

func (c *Credentials) askPassword(side string, p Prompter) error {
	if p == nil {
		return fmt.Errorf("%s server: %w: set username and password or api_key in the config", side, ErrNoCredentials)
	}
	var err error
	c.Password, err = p.Prompt(side+" password", true)
	return err
}

// AskLogin asks for a username and password after the server wanted them.
func (c *Credentials) AskLogin(side string, p Prompter) error {
	if p != nil {
		var err error
		if c.Username, err = p.Prompt(side+" username", false); err != nil {
			return err
		}
	}
	return c.askPassword(side, p)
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
