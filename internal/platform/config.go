package platform

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Supported AppConfig.DataSourceMode values.
const (
	DataSourceLive    = "live"
	DataSourceOffline = "offline"
)

// AppConfig stores cross-platform persistent application settings.
type AppConfig struct {
	DataSourceMode   string `json:"dataSourceMode"`             // "live" | "offline"
	OfflineBundleDir string `json:"offlineBundleDir,omitempty"` // active or last chosen offline bundle dir
	LastExportDir    string `json:"lastExportDir,omitempty"`    // last export destination
}

// DefaultAppConfig returns the default AppConfig ("live" mode).
func DefaultAppConfig() AppConfig {
	return AppConfig{
		DataSourceMode: DataSourceLive,
	}
}

func normalizeAppConfig(cfg AppConfig) AppConfig {
	switch strings.ToLower(strings.TrimSpace(cfg.DataSourceMode)) {
	case DataSourceOffline:
		cfg.DataSourceMode = DataSourceOffline
	default:
		cfg.DataSourceMode = DataSourceLive
	}
	cfg.OfflineBundleDir = strings.TrimSpace(cfg.OfflineBundleDir)
	cfg.LastExportDir = strings.TrimSpace(cfg.LastExportDir)
	return cfg
}

// LoadAppConfigFrom loads the application configuration from path,
// falling back to DefaultAppConfig() if missing, unreadable, or corrupt.
func LoadAppConfigFrom(path string) AppConfig {
	if strings.TrimSpace(path) == "" {
		return DefaultAppConfig()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return DefaultAppConfig()
	}
	var cfg AppConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return DefaultAppConfig()
	}
	return normalizeAppConfig(cfg)
}

// SaveAppConfigTo atomically persists cfg to path with 0700 parent dir and 0600 file permissions.
func SaveAppConfigTo(path string, cfg AppConfig) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("配置文件路径为空")
	}

	normalized := normalizeAppConfig(cfg)
	data, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	ChownToSudoUser(dir)

	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600)
	ChownToSudoUser(path)
	ok = true
	return nil
}
