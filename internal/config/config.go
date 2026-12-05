// Package config loads the API key and the optional config file.
package config

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// KeychainService is the Keychain service name that holds the API key.
const KeychainService = "mochi-api-key"

// EnvKey is the environment variable that overrides the Keychain.
const EnvKey = "MOCHI_API_KEY"

// ErrNoKey means neither the environment nor the Keychain has a key.
var ErrNoKey = errors.New("no Mochi API key found. Add one to the Keychain with:\n" +
	"  security add-generic-password -a \"$USER\" -s " + KeychainService + " -w\n" +
	"or set " + EnvKey)

// LoadKey returns the API key from MOCHI_API_KEY, else the macOS Keychain.
// getenv is os.Getenv in production.
func LoadKey(getenv func(string) string) (string, error) {
	if k := strings.TrimSpace(getenv(EnvKey)); k != "" {
		return k, nil
	}
	// The key travels over the child's stdout, never through argv.
	out, err := exec.Command("security", "find-generic-password", "-s", KeychainService, "-w").Output()
	if err != nil {
		return "", ErrNoKey
	}
	if k := strings.TrimSpace(string(out)); k != "" {
		return k, nil
	}
	return "", ErrNoKey
}

// Config is ~/.config/mochicli/config.toml. Every field is optional.
type Config struct {
	// DefaultDeck is the deck id or path used when a command takes --deck
	// and none is given.
	DefaultDeck string `toml:"default_deck"`
	// CachePath is the SQLite cache file.
	CachePath string `toml:"cache_path"`
	// MaxAge is how old the cache may be before reads sync it, as a Go
	// duration such as "1h". Empty means never sync automatically.
	MaxAge string `toml:"max_age"`
	// StateDir holds the write log.
	StateDir string `toml:"state_dir"`
}

// MaxAgeDuration parses MaxAge. Zero means no automatic sync.
func (c Config) MaxAgeDuration() (time.Duration, error) {
	if c.MaxAge == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(c.MaxAge)
	if err != nil {
		return 0, fmt.Errorf("config: max_age: %w", err)
	}
	return d, nil
}

// Path returns the config file location, honoring XDG_CONFIG_HOME.
func Path(getenv func(string) string, home string) string {
	if x := getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "mochicli", "config.toml")
	}
	return filepath.Join(home, ".config", "mochicli", "config.toml")
}

// Load reads the config file at path, filling defaults. A missing file is
// not an error.
func Load(path, home string) (Config, error) {
	var c Config
	if _, err := os.Stat(path); err == nil {
		md, err := toml.DecodeFile(path, &c)
		if err != nil {
			return c, fmt.Errorf("config: %s: %w", path, err)
		}
		// Unknown keys are errors, which also rejects an api_key entry: the
		// key only comes from the Keychain or the environment.
		if und := md.Undecoded(); len(und) > 0 {
			return c, fmt.Errorf("config: %s: unknown key %q", path, und[0].String())
		}
	}
	if c.CachePath == "" {
		c.CachePath = filepath.Join(home, "Library", "Caches", "mochicli", "cache.db")
	}
	if c.StateDir == "" {
		c.StateDir = filepath.Join(home, "Library", "Application Support", "mochicli")
	}
	c.CachePath = expand(c.CachePath, home)
	c.StateDir = expand(c.StateDir, home)
	if _, err := c.MaxAgeDuration(); err != nil {
		return c, err
	}
	return c, nil
}

func expand(p, home string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}
