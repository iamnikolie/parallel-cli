package config

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// DefaultBaseURL is the Parallel API root. PARALLEL_BASE_URL overrides it (proxies, tests).
const DefaultBaseURL = "https://api.parallel.ai"

// DefaultProfile is used when neither --config nor PARALLEL_CONFIG names one.
const DefaultProfile = "default"

type Config struct {
	APIKey  string `yaml:"api_key"`
	BaseURL string `yaml:"base_url,omitempty"`
}

// Validate errors when no API key is configured.
func (c *Config) Validate() error {
	if c.APIKey == "" {
		return fmt.Errorf("API key not set: run 'para config init' or set PARALLEL_API_KEY (get a key at https://platform.parallel.ai)")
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
	return path, nil
}
