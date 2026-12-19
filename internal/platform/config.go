package platform

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Default WeMM-Embedding-Omni-3B + RelateDB KG settings.
const (
	DefaultKGEndpoint          = ""
	DefaultKGModel             = "wemm-embedding-omni"
	DefaultKGDimensions        = 512
	DefaultKGMCPPort           = 17475
	DefaultKGMaxDocVisualPages = 8
	DefaultKGAutoSyncMinutes   = 30

	KGEmbedModeRemote = "remote"
	KGEmbedModeLocal  = "local"
)

// KGConfig stores persistent Knowledge Graph & Multimodal Vector settings.
type KGConfig struct {
	Enabled           bool   `json:"enabled"`
	EmbedMode         string `json:"embedMode,omitempty"`       // "local" (managed llama-server + 0.9B GGUF) | "remote" (OpenAI/Unsloth/vLLM endpoint)
	LocalModelDir     string `json:"localModelDir,omitempty"`   // optional custom offline folder holding language-Q6_K.gguf + mmproj.gguf
	LocalRecentDays   int    `json:"localRecentDays,omitempty"` // local CPU image recency cap: 0=365d default, -1=all history, >0=days
	Endpoint          string `json:"endpoint"`
	Model             string `json:"model"`
	Dimensions        int    `json:"dimensions"`
	APIKey            string `json:"apiKey,omitempty"`
	EnableMCP         bool   `json:"enableMcp"`
	MCPPort           int    `json:"mcpPort"`
	MCPToken          string `json:"mcpToken,omitempty"`
	AutoSyncMinutes   int    `json:"autoSyncMinutes"` // -1 = disabled, 0 = legacy default (30), 5..1440 = interval in minutes
	IndexImages       bool   `json:"indexImages"`
	IndexAudio        bool   `json:"indexAudio"`
	IndexVideo        bool   `json:"indexVideo"`
	IndexDocs         bool   `json:"indexDocs"`
	MaxDocVisualPages int    `json:"maxDocVisualPages"`
}

// DefaultKGConfig returns the default Knowledge Graph configuration (offline local model by default).
func DefaultKGConfig() KGConfig {
	return KGConfig{
		Enabled:           false,
		EmbedMode:         KGEmbedModeLocal,
		Endpoint:          DefaultKGEndpoint,
		Model:             DefaultKGModel,
		Dimensions:        DefaultKGDimensions,
		EnableMCP:         false,
		MCPPort:           DefaultKGMCPPort,
		AutoSyncMinutes:   DefaultKGAutoSyncMinutes,
		IndexImages:       true,
		IndexAudio:        true,
		IndexVideo:        true,
		IndexDocs:         true,
		MaxDocVisualPages: DefaultKGMaxDocVisualPages,
	}
}

// NormalizeKGConfig fills missing defaults and bounds numeric values cleanly.
// Endpoint is intentionally preserved as "" when unset so private data is never sent to an external server by default.
func NormalizeKGConfig(cfg KGConfig) KGConfig {
	cfg.EmbedMode = strings.ToLower(strings.TrimSpace(cfg.EmbedMode))
	cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	if cfg.EmbedMode == "" {
		if cfg.Endpoint != "" || cfg.APIKey != "" {
			cfg.EmbedMode = KGEmbedModeRemote
		} else {
			cfg.EmbedMode = KGEmbedModeLocal
		}
	} else if cfg.EmbedMode != KGEmbedModeLocal {
		cfg.EmbedMode = KGEmbedModeRemote
	}
	cfg.LocalModelDir = strings.TrimSpace(cfg.LocalModelDir)
	if cfg.LocalRecentDays < 0 {
		cfg.LocalRecentDays = -1
	} else if cfg.LocalRecentDays > 3650 {
		cfg.LocalRecentDays = 3650
	}
	cfg.Model = strings.TrimSpace(cfg.Model)
	if cfg.Model == "" {
		cfg.Model = DefaultKGModel
	}
	if cfg.EmbedMode == KGEmbedModeLocal {
		// 0.9B GGUF supports MRL dims 64..1024 (default 512).
		if cfg.Dimensions <= 0 || cfg.Dimensions > 1024 {
			cfg.Dimensions = DefaultKGDimensions
		}
	} else if cfg.Dimensions <= 0 || cfg.Dimensions > 2048 {
		cfg.Dimensions = DefaultKGDimensions
	}
	cfg.MCPToken = strings.TrimSpace(cfg.MCPToken)
	if cfg.MCPPort < 1024 || cfg.MCPPort > 65535 {
		cfg.MCPPort = DefaultKGMCPPort
	}
	switch {
	case cfg.AutoSyncMinutes < 0:
		cfg.AutoSyncMinutes = -1
	case cfg.AutoSyncMinutes == 0:
		cfg.AutoSyncMinutes = DefaultKGAutoSyncMinutes
	case cfg.AutoSyncMinutes < 5:
		cfg.AutoSyncMinutes = 5
	case cfg.AutoSyncMinutes > 1440:
		cfg.AutoSyncMinutes = 1440
	}
	if cfg.MaxDocVisualPages <= 0 || cfg.MaxDocVisualPages > 32 {
		cfg.MaxDocVisualPages = DefaultKGMaxDocVisualPages
	}
	return cfg
}

// AppConfig stores cross-platform persistent application settings.
type AppConfig struct {
	LastExportDir string    `json:"lastExportDir,omitempty"` // last export destination
	KG            *KGConfig `json:"kg,omitempty"`            // knowledge graph & multimodal embedding config
}

// EffectiveKG returns the normalized KG configuration, falling back to DefaultKGConfig when unset.
func (c AppConfig) EffectiveKG() KGConfig {
	if c.KG == nil {
		return DefaultKGConfig()
	}
	return NormalizeKGConfig(*c.KG)
}

// DefaultAppConfig returns the default AppConfig.
func DefaultAppConfig() AppConfig {
	return AppConfig{}
}

func normalizeAppConfig(cfg AppConfig) AppConfig {
	cfg.LastExportDir = strings.TrimSpace(cfg.LastExportDir)
	if cfg.KG != nil {
		norm := NormalizeKGConfig(*cfg.KG)
		cfg.KG = &norm
	}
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
