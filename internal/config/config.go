// Package config reads foyle's configuration file: one key=value pair per
// line, with blank lines and lines starting with # ignored.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Config holds the settings read from the configuration file.
type Config struct {
	// Dest is the directory archives are written under.
	Dest string
	// Path is the folder layout template under Dest, as written: no ~
	// expansion.
	Path string
	// Frontmatter is the absolute path of the frontmatter template file,
	// or empty for none.
	Frontmatter string
	// Remote is the name of the git remote whose URL feeds .remote.
	Remote string
}

// DefaultPath returns the configuration file's location,
// ~/.config/foyle/config.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("config path: %w", err)
	}
	return filepath.Join(home, ".config", "foyle", "config"), nil
}

// Load reads the configuration file at path. A missing file gives a zero
// Config and no error.
func Load(path string) (Config, error) {
	var cfg Config
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("read config: %w", err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for n := 1; scanner.Scan(); n++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return Config{}, fmt.Errorf("%s line %d: want key=value", path, n)
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch key {
		case "dest":
			if cfg.Dest, err = expandTilde(value); err != nil {
				return Config{}, fmt.Errorf("%s line %d: %w", path, n, err)
			}
			// The pre-end hook runs inside the worktree it's about to
			// delete, so a relative dest would archive into it.
			if !filepath.IsAbs(cfg.Dest) {
				return Config{}, fmt.Errorf("%s line %d: dest %q is not an absolute path", path, n, value)
			}
		case "path":
			cfg.Path = value
		case "frontmatter":
			if cfg.Frontmatter, err = resolveRelative(path, value); err != nil {
				return Config{}, fmt.Errorf("%s line %d: %w", path, n, err)
			}
		case "remote":
			cfg.Remote = value
		default:
			return Config{}, fmt.Errorf("%s line %d: unknown key %q", path, n, key)
		}
	}
	if err := scanner.Err(); err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	return cfg, nil
}

// resolveRelative expands a leading ~ in value and joins a relative result
// with the directory of configPath as given. Symlinks aren't resolved, so a
// config linked in from elsewhere finds files next to the link.
func resolveRelative(configPath, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	value, err := expandTilde(value)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(value) {
		return value, nil
	}
	return filepath.Abs(filepath.Join(filepath.Dir(configPath), value))
}

// expandTilde replaces a leading ~ (alone or followed by /) with the home
// directory.
func expandTilde(value string) (string, error) {
	if value != "~" && !strings.HasPrefix(value, "~/") {
		return value, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expand ~: %w", err)
	}
	return filepath.Join(home, value[1:]), nil
}
