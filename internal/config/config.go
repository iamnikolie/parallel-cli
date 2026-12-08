package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"

	"gopkg.in/yaml.v3"
)

// DefaultBaseURL is the Parallel API root. PARALLEL_BASE_URL overrides it (proxies, tests).
const DefaultBaseURL = "https://api.parallel.ai"

// DefaultProfile is used when neither --config nor PARALLEL_CONFIG names one.
const DefaultProfile = "default"

type Config struct {
	APIKey  string `yaml:"api_key"`
	BaseURL string `yaml:"base_url,omitempty"`
	// Warnings are problems found while loading that do not stop the command.
	Warnings []string `yaml:"-"`
}

// Validate errors when no API key is configured or the base URL could send it
// somewhere unsafe.
func (c *Config) Validate() error {
	if c.APIKey == "" {
		return fmt.Errorf("API key not set: run 'para config init' or set PARALLEL_API_KEY (get a key at https://platform.parallel.ai)")
	}
	return CheckBaseURL(c.BaseURL)
}

// CheckBaseURL accepts https URLs, and plain http only to a loopback host: the
// API key travels in request headers to whatever host this names.
func CheckBaseURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return fmt.Errorf("base URL %q: want https://host", s)
	}
	if u.User != nil {
		return fmt.Errorf("base URL %q: must not carry credentials", u.Redacted())
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopback(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("base URL %q: plain http is allowed only to localhost; the API key would cross the network unencrypted", s)
	}
	return fmt.Errorf("base URL %q: want https://host", s)
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

var profileName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// checkProfile keeps a profile name to one path element under the config base.
func checkProfile(profile string) error {
	if !profileName.MatchString(profile) || profile == "." || profile == ".." {
		return fmt.Errorf("profile %q: use letters, digits, '_', '-' and '.' only", profile)
	}
	return nil
}

// home returns the config dir for a profile. PARALLEL_CLI_HOME overrides the base
// (test escape hatch); the default base is ~/.parallel-cli.
func home(profile string) (string, error) {
	base := os.Getenv("PARALLEL_CLI_HOME")
	if base == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(h, ".parallel-cli")
	}
	if profile == "" {
		profile = DefaultProfile
	}
	if err := checkProfile(profile); err != nil {
		return "", err
	}
	return filepath.Join(base, profile), nil
}

// Path returns the config file path for a profile.
func Path(profile string) (string, error) {
	dir, err := home(profile)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.yaml"), nil
}

// Load reads the profile's config file. PARALLEL_API_KEY and PARALLEL_BASE_URL override
// the file values; a missing file is not an error.
func Load(profile string) (*Config, error) {
	cfg := &Config{}
	path, err := Path(profile)
	if err != nil {
		return nil, fmt.Errorf("config.Load: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("config.Load: %w", err)
	}
	if err == nil {
		if e := yaml.Unmarshal(data, cfg); e != nil {
			return nil, fmt.Errorf("config.Load: parse %s: %w", path, e)
		}
		if w := looseMode(path); w != "" {
			cfg.Warnings = append(cfg.Warnings, w)
		}
	}
	if env := os.Getenv("PARALLEL_API_KEY"); env != "" {
		cfg.APIKey = env
	}
	if env := os.Getenv("PARALLEL_BASE_URL"); env != "" {
		cfg.BaseURL = env
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	return cfg, nil
}

// Save writes the key to ~/.parallel-cli/<profile>/config.yaml (dir 0700, file 0600).
func Save(apiKey, profile string) (string, error) {
	path, err := Path(profile)
	if err != nil {
		return "", fmt.Errorf("config.Save: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("config.Save: mkdir: %w", err)
	}
	data, err := yaml.Marshal(Config{APIKey: apiKey})
	if err != nil {
		return "", fmt.Errorf("config.Save: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", fmt.Errorf("config.Save: %w", err)
	}
	// WriteFile and MkdirAll keep the mode of what already exists; tighten both.
	if err := os.Chmod(path, 0o600); err != nil {
		return "", fmt.Errorf("config.Save: %w", err)
	}
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("config.Save: %w", err)
	}
	return path, nil
}

// looseMode names a config file that others on the machine can read or write.
// Unix permission bits mean nothing on Windows, so it stays silent there.
func looseMode(path string) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm()&0o077 == 0 {
		return ""
	}
	return fmt.Sprintf("%s is mode %04o: other users may read the API key; run chmod 600 %s", path, st.Mode().Perm(), path)
}
