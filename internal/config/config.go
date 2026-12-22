// Package config loads ~/.config/agent-ledger/config.toml.
package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Agent is the per-agent section.
type Agent struct {
	Enabled *bool    `toml:"enabled"`
	Roots   []string `toml:"roots"`
}

// Prune is the [prune] section.
type Prune struct {
	OlderThan string `toml:"older_than"`
	MinIdle   string `toml:"min_idle"`
}

// Storage is the [storage] section.
type Storage struct {
	// ExtractImages stores inline base64 images once in ledger.media instead
	// of inside each record.
	ExtractImages bool `toml:"extract_images"`
}

// Config is the whole file.
type Config struct {
	DSN     string           `toml:"dsn"`
	Host    string           `toml:"host"`
	Prune   Prune            `toml:"prune"`
	Storage Storage          `toml:"storage"`
	Agents  map[string]Agent `toml:"agents"`
}

// DefaultPath returns the default config location.
func DefaultPath() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "agent-ledger", "config.toml")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "agent-ledger", "config.toml")
}

// Load reads path; a missing file at the default path yields an empty config.
func Load(path string, explicit bool) (Config, error) {
	var c Config
	_, err := toml.DecodeFile(path, &c)
	if err != nil && errors.Is(err, fs.ErrNotExist) && !explicit {
		return Config{}, nil
	}
	if c.Agents == nil {
		c.Agents = map[string]Agent{}
	}
	return c, err
}

// Enabled reports whether an agent is enabled; agents are on by default.
func (c Config) Enabled(agent string) bool {
	a, ok := c.Agents[agent]
	return !ok || a.Enabled == nil || *a.Enabled
}

// Roots returns configured roots for an agent with ~ expanded, or nil.
func (c Config) Roots(agent, home string) []string {
	var out []string
	for _, r := range c.Agents[agent].Roots {
		out = append(out, Expand(r, home))
	}
	return out
}

// Expand replaces a leading ~ with home.
func Expand(p, home string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}
