// Package config is Apograph's YAML configuration: the embedded defaults,
// the user's file laid over them, and the credentials it names.
package config

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Anastylosis/Apograph/internal/server"
	"gopkg.in/yaml.v3"
)

//go:embed default.yaml
var defaultYAML []byte

// DefaultYAML is the commented default file `config init` writes.
func DefaultYAML() []byte { return bytes.Clone(defaultYAML) }

type Config struct {
	Mode        string     `yaml:"mode"`
	Source      Side       `yaml:"source"`
	Destination Side       `yaml:"destination"`
	Layout      Layout     `yaml:"layout"`
	Copy        Copy       `yaml:"copy"`
	Verify      Verify     `yaml:"verify"`
	Extras      Extras     `yaml:"extras"`
	Quarantine  Quarantine `yaml:"quarantine"`
	Identify    Identify   `yaml:"identify"`
	SameScene   SameScene  `yaml:"same_scene"`
	Ignore      Ignore     `yaml:"ignore"`
	// ExcludeFiles are oshashes of source files no run touches.
	ExcludeFiles []string `yaml:"exclude_files"`
	List         string   `yaml:"list"`
	Journal      string   `yaml:"journal"`
	Reports      string   `yaml:"reports"`
	MCP          MCP      `yaml:"mcp"`
}

// MCP is what `apograph mcp` may do for an AI app.
type MCP struct {
	// Allow names the groups of changes the app may make; none by default.
	Allow []string `yaml:"allow"`
}

// The groups of mcp.allow.
const (
	AllowList    = "list"
	AllowRun     = "run"
	AllowRename  = "rename"
	AllowLibrary = "library"
	AllowRestore = "restore"
)

var MCPGroups = []string{AllowList, AllowRun, AllowRename, AllowLibrary, AllowRestore}

// ErrMCPAllow does not quote the config, so `apograph mcp` can pass it on.
var ErrMCPAllow = errors.New("mcp.allow names a group that does not exist; the groups are " + strings.Join(MCPGroups, ", "))

func (m MCP) validate() error {
	for _, g := range m.Allow {
		if !slices.Contains(MCPGroups, g) {
			return ErrMCPAllow
		}
	}
	return nil
}

// Side is one library: its media server and the host holding its files.
type Side struct {
	Server Server `yaml:"server"`
	SSH    SSH    `yaml:"ssh"`
	// Paths maps a server path prefix to the host path it stands for.
	Paths     map[string]string `yaml:"paths"`
	Generated string            `yaml:"generated"`
	Staging   string            `yaml:"staging"`
}

const (
	KindStash = "stash"
	KindCove  = "cove"
)

type Server struct {
	Kind         string `yaml:"kind"`
	URL          string `yaml:"url"`
	APIKey       string `yaml:"api_key"`
	APIKeyEnv    string `yaml:"api_key_env"`
	APIKeyFile   string `yaml:"api_key_file"`
	Username     string `yaml:"username"`
	Password     string `yaml:"password"`
	PasswordEnv  string `yaml:"password_env"`
	PasswordFile string `yaml:"password_file"`
}

type SSH struct {
	Host             string `yaml:"host"`
	Port             int    `yaml:"port"`
	User             string `yaml:"user"`
	Key              string `yaml:"key"`
	KnownHosts       string `yaml:"known_hosts"`
	AcceptNewHostKey bool   `yaml:"accept_new_host_key"`
	Direct           string `yaml:"direct"`
}

type Layout struct {
	DestRoot          string              `yaml:"dest_root"`
	Brands            []string            `yaml:"brands"`
	BrandStudios      map[string][]string `yaml:"brand_studios"`
	Dated             string              `yaml:"dated"`
	Undated           string              `yaml:"undated"`
	UnidentifiedDir   string              `yaml:"unidentified_dir"`
	MaxPerformers     int                 `yaml:"max_performers"`
	ExcludeGenders    []string            `yaml:"exclude_genders"`
	CodeMaxLen        int                 `yaml:"code_max_len"`
	MaxNameBytes      int                 `yaml:"max_name_bytes"`
	DuplicatesBox     string              `yaml:"duplicates_box"`
	DurationTolerance float64             `yaml:"duration_tolerance"`
	KeepDuplicates    []string            `yaml:"keep_duplicates"`
}

type Copy struct {
	Streams int    `yaml:"streams"`
	Key     string `yaml:"key"`
	BWLimit string `yaml:"bwlimit"`
}

// Limit is bwlimit in bytes per second, 0 for none.
func (c Copy) Limit() (int64, error) {
	if c.BWLimit == "" {
		return 0, nil
	}
	num, unit := c.BWLimit, int64(1)
	switch strings.ToUpper(num[len(num)-1:]) {
	case "K":
		unit = 1 << 10
	case "M":
		unit = 1 << 20
	case "G":
		unit = 1 << 30
	}
	if unit > 1 {
		num = num[:len(num)-1]
	}
	n, err := strconv.ParseFloat(num, 64)
	// Below 1 KiB/s rsync's own unit rounds to no limit at all.
	if err != nil || math.IsNaN(n) || n*float64(unit) < 1<<10 || n*float64(unit) > 1<<50 {
		return 0, fmt.Errorf("copy.bwlimit: %q is not a rate like 80M (bytes per second; K, M or G)", c.BWLimit)
	}
	return int64(n * float64(unit)), nil
}

// SameScene decides about source files whose scene the destination has in
// another encode.
type SameScene struct {
	Mode string `yaml:"mode"`
	// KeepBoth are source oshashes to bring over all the same.
	KeepBoth []string `yaml:"keep_both"`
	// KeepSource are source oshashes that replace the destination's file.
	KeepSource []string `yaml:"keep_source"`
	// KeepDestination maps a source oshash to the oshash of the
	// destination's file kept in its place.
	KeepDestination map[string]string `yaml:"keep_destination"`
}

func (s SameScene) validate() error {
	var errs []error
	if !slices.Contains([]string{"keep_best", "ask", "keep_both"}, s.Mode) {
		errs = append(errs, fmt.Errorf("same_scene.mode must be keep_best, ask or keep_both, not %q", s.Mode))
	}
	under := map[string]string{}
	for h := range s.KeepDestination {
		under[h] = "keep_destination"
	}
	for _, l := range []struct {
		name string
		list []string
	}{{"keep_both", s.KeepBoth}, {"keep_source", s.KeepSource}} {
		for _, h := range l.list {
			if !IsOshash(h) {
				errs = append(errs, fmt.Errorf("same_scene.%s: %q is not an oshash", l.name, h))
			}
			if other, ok := under[h]; ok && other != l.name {
				errs = append(errs, fmt.Errorf("same_scene: %s is under both %s and %s", h, other, l.name))
			}
			under[h] = l.name
		}
	}
	for src, dst := range s.KeepDestination {
		if !IsOshash(src) || !IsOshash(dst) || src == dst {
			errs = append(errs, fmt.Errorf("same_scene.keep_destination: %q: %q must be the source file's oshash and the destination file's", src, dst))
		}
	}
	return errors.Join(errs...)
}

// Ignore names what other tools hold in the destination library.
type Ignore struct {
	Tags []string `yaml:"tags"`
	// Paths are destination host folders.
	Paths []string `yaml:"paths"`
}

func (i Ignore) validate() error {
	var errs []error
	for _, p := range i.Paths {
		if !strings.HasPrefix(p, "/") {
			errs = append(errs, fmt.Errorf("ignore.paths: %q must be an absolute host path", p))
		}
	}
	return errors.Join(errs...)
}

type Verify struct {
	Gentle bool `yaml:"gentle"`
	// Checksum is which files get a sha256 on both hosts: all, copied or none.
	Checksum string `yaml:"checksum"`
}

// ChecksumPresent says whether files the destination already had get a sha256.
func (v Verify) ChecksumPresent() bool { return v.Checksum == "all" }

// ChecksumCopied says whether the files a run copies get a sha256.
func (v Verify) ChecksumCopied() bool { return v.Checksum != "none" }

// CopyTarget is how the source host reaches the destination for copies.
func (c *Config) CopyTarget() (host string, port int) {
	d := c.Destination.SSH
	host, port = d.Host, d.Port
	if d.Direct != "" {
		host = d.Direct
		if h, p, err := net.SplitHostPort(d.Direct); err == nil {
			host = h
			if n, err := strconv.Atoi(p); err == nil {
				port = n
			}
		}
	}
	if port == 0 {
		port = 22
	}
	return host, port
}

type Extras struct {
	Subtitles bool   `yaml:"subtitles"`
	Previews  bool   `yaml:"previews"`
	Generate  bool   `yaml:"generate"`
	Flatten   bool   `yaml:"flatten"`
	Links     string `yaml:"links"`
	Photos    Photos `yaml:"photos"`
}

type Photos struct {
	From []string `yaml:"from"`
	Dir  string   `yaml:"dir"`
}

type Quarantine struct {
	Days int    `yaml:"days"`
	Dir  string `yaml:"dir"`
	// DestinationDir is the destination's own quarantine, for files a
	// better encode replaced.
	DestinationDir string `yaml:"destination_dir"`
}

type Identify struct {
	StashBoxes      []StashBox `yaml:"stash_boxes"`
	SkipMultipleTag string     `yaml:"skip_multiple_tag"`
}

type StashBox struct {
	Endpoint   string `yaml:"endpoint"`
	APIKey     string `yaml:"api_key"`
	APIKeyEnv  string `yaml:"api_key_env"`
	APIKeyFile string `yaml:"api_key_file"`
}

// Key resolves the box's API key like a server's.
func (b StashBox) Key() (string, error) {
	return secret("api_key", b.APIKey, b.APIKeyEnv, ExpandHome(b.APIKeyFile))
}

// StashBox finds a configured box by endpoint.
func (c *Config) StashBox(endpoint string) (StashBox, bool) {
	for _, b := range c.Identify.StashBoxes {
		if b.Endpoint == endpoint {
			return b, true
		}
	}
	return StashBox{}, false
}

// DefaultPath is $XDG_CONFIG_HOME/apograph/config.yaml.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "apograph", "config.yaml"), nil
}

// Default is the embedded defaults alone.
func Default() *Config {
	var c Config
	if err := decode(defaultYAML, &c); err != nil {
		panic("config: embedded defaults: " + err.Error())
	}
	return &c
}

// Load reads path over the defaults. Unknown keys are an error, so a typo
// cannot silently fall back to a default. A relative list, journal or reports path is taken
// from the config file's folder.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(data)
	if err != nil {
		return nil, err
	}
	for _, p := range []*string{&c.List, &c.Journal, &c.Reports} {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(filepath.Dir(path), *p)
		}
	}
	return c, nil
}

// Parse is Load from bytes.
func Parse(data []byte) (*Config, error) {
	c := Default()
	if err := decode(data, c); err != nil {
		return nil, err
	}
	c.expand()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

func decode(data []byte, c *Config) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("config: %w", err)
	}
	return nil
}

func (c *Config) expand() {
	for _, s := range []*Side{&c.Source, &c.Destination} {
		s.SSH.Key = ExpandHome(s.SSH.Key)
		s.SSH.KnownHosts = ExpandHome(s.SSH.KnownHosts)
		s.Server.APIKeyFile = ExpandHome(s.Server.APIKeyFile)
		s.Server.PasswordFile = ExpandHome(s.Server.PasswordFile)
	}
	for i, g := range c.Layout.ExcludeGenders {
		c.Layout.ExcludeGenders[i] = server.NormalizeGender(g)
	}
	c.List = ExpandHome(c.List)
	c.Journal = ExpandHome(c.Journal)
	if c.Journal == "" {
		c.Journal = stateDir("journal")
	}
	c.Reports = ExpandHome(c.Reports)
	if c.Reports == "" {
		c.Reports = stateDir("reports")
	}
}

func stateDir(name string) string {
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "apograph", name)
}

// Validate checks what every command relies on. Fields only some steps use
// are checked by those steps, and reported by doctor.
func (c *Config) Validate() error {
	var errs []error
	if c.Mode != "move" && c.Mode != "copy" {
		errs = append(errs, fmt.Errorf("mode must be move or copy, not %q", c.Mode))
	}
	for _, s := range []struct {
		name string
		side *Side
	}{{"source", &c.Source}, {"destination", &c.Destination}} {
		if k := s.side.Server.Kind; k != KindStash && k != KindCove {
			errs = append(errs, fmt.Errorf("%s.server.kind must be stash or cove, not %q", s.name, k))
		}
		for from, to := range s.side.Paths {
			if !strings.HasPrefix(from, "/") || !strings.HasPrefix(to, "/") {
				errs = append(errs, fmt.Errorf("%s.paths: %q -> %q: both sides must be absolute", s.name, from, to))
			}
		}
	}
	seen := map[string]string{}
	for brand, subs := range c.Layout.BrandStudios {
		for _, sub := range subs {
			k := strings.ToLower(sub)
			if other, ok := seen[k]; ok && other != brand {
				errs = append(errs, fmt.Errorf("layout.brand_studios: %q is claimed by both %q and %q", sub, other, brand))
			}
			seen[k] = brand
		}
	}
	if c.Layout.UnidentifiedDir == "" || strings.Contains(c.Layout.UnidentifiedDir, "/") {
		errs = append(errs, errors.New("layout.unidentified_dir must be one folder name"))
	}
	if c.Copy.Streams < 1 {
		errs = append(errs, errors.New("copy.streams must be at least 1"))
	}
	if _, err := c.Copy.Limit(); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs, c.validateQuarantine())
	if err := c.SameScene.validate(); err != nil {
		errs = append(errs, err)
	}
	if !slices.Contains([]string{"all", "copied", "none"}, c.Verify.Checksum) {
		errs = append(errs, fmt.Errorf("verify.checksum must be all, copied or none, not %q", c.Verify.Checksum))
	}
	errs = append(errs, c.Ignore.validate(), c.MCP.validate())
	for _, h := range c.ExcludeFiles {
		if !IsOshash(h) {
			errs = append(errs, fmt.Errorf("exclude_files: %q is not an oshash (16 hex digits; the dry run shows them)", h))
		}
	}
	if (len(c.Extras.Photos.From) == 0) != (c.Extras.Photos.Dir == "") {
		errs = append(errs, errors.New("extras.photos needs both from and dir, or neither"))
	}
	for _, p := range append(append([]string{c.Extras.Links, c.Extras.Photos.Dir}, c.Extras.Photos.From...), c.Destination.Generated, c.Source.Generated) {
		if p != "" && !strings.HasPrefix(p, "/") {
			errs = append(errs, fmt.Errorf("%q: extras and generated folders are absolute host paths", p))
		}
	}
	for _, g := range c.Layout.ExcludeGenders {
		if !slices.Contains(server.Genders, g) {
			errs = append(errs, fmt.Errorf("layout.exclude_genders: %q is not one of %s", g, strings.Join(server.Genders, ", ")))
		}
	}
	if c.Layout.MaxPerformers < 1 {
		errs = append(errs, errors.New("layout.max_performers must be at least 1"))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return nil
}

// IsOshash says whether s is written like an oshash: 16 lowercase hex digits.
func IsOshash(s string) bool {
	return len(s) == 16 && strings.Trim(s, "0123456789abcdef") == ""
}

func (c *Config) validateQuarantine() error {
	var errs []error
	if c.Quarantine.Days < 0 {
		errs = append(errs, errors.New("quarantine.days must not be negative"))
	}
	for name, dir := range map[string]string{"dir": c.Quarantine.Dir, "destination_dir": c.Quarantine.DestinationDir} {
		if dir != "" && !strings.HasPrefix(dir, "/") {
			errs = append(errs, fmt.Errorf("quarantine.%s: %q must be an absolute host path", name, dir))
		}
	}
	if s, d := c.Source.SSH, c.Destination.SSH; c.Quarantine.Dir != "" && s.Host == d.Host && s.Port == d.Port &&
		filepath.Clean(c.Quarantine.Dir) == filepath.Clean(c.Quarantine.DestinationDir) {
		errs = append(errs, errors.New("quarantine: dir and destination_dir are on one host and must differ"))
	}
	return errors.Join(errs...)
}

// ExpandHome replaces a leading ~/ with the user's home directory.
func ExpandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, p[1:])
}
