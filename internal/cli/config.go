package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type credentials struct {
	URL   string `json:"url,omitempty"`
	Token string `json:"token,omitempty"`
}

type configuration struct {
	DefaultProfile string                 `json:"defaultProfile,omitempty"`
	Profiles       map[string]credentials `json:"profiles"`
}

func configPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "arka", "config.json"), nil
}

func readConfig() (configuration, error) {
	cfg := configuration{Profiles: make(map[string]credentials)}
	path, err := configPath()
	if err != nil {
		return cfg, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	var stored struct {
		configuration
		credentials
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return cfg, fmt.Errorf("invalid Arka configuration in %s", path)
	}
	if stored.Profiles != nil {
		cfg = stored.configuration
	} else if stored.Token != "" || stored.URL != "" {
		cfg.Profiles["default"] = stored.credentials
	}
	return cfg, nil
}

func (cfg configuration) selected(profile string) string {
	return firstNonempty(profile, cfg.DefaultProfile, "default")
}

func (cfg configuration) save() error {
	path, err := configPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	enc := json.NewEncoder(file)
	enc.SetIndent("", "  ")
	writeErr := enc.Encode(cfg)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
