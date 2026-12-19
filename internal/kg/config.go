package kg

import (
	"strings"

	"wememo/internal/localai"
)

// GenerateMCPToken mints a cryptographically random 256-bit (64 hex chars) Bearer token
// persisted in config.json (mode 0600) so external agents stay connected across restarts.
func GenerateMCPToken() string {
	return localai.RandomHex(32)
}

// Default Knowledge Graph & WeMM-Embedding-Omni settings.
const (
	DefaultEndpoint          = ""
	DefaultModel             = "wemm-embedding-omni"
	DefaultDimensions        = 512
	DefaultMCPPort           = 17475
	DefaultMaxDocVisualPages = 8
	DefaultAutoSyncMinutes   = 30

	EmbedModeRemote = "remote"
	EmbedModeLocal  = "local"
)

// Config stores persistent Knowledge Graph & Multimodal Vector settings.
type Config struct {
	Enabled           bool   `json:"enabled"`
	EmbedMode         string `json:"embedMode,omitempty"`     // "local" | "remote"
	LocalModelDir     string `json:"localModelDir,omitempty"` // optional custom offline folder holding language-Q4_K_M.gguf + mmproj.gguf
	Endpoint          string `json:"endpoint"`
	Model             string `json:"model"`
	Dimensions        int    `json:"dimensions"`
	APIKey            string `json:"apiKey,omitempty"`
	EnableMCP         bool   `json:"enableMcp"`
	MCPPort           int    `json:"mcpPort"`
	MCPToken          string `json:"mcpToken,omitempty"`
	AutoSyncMinutes   int    `json:"autoSyncMinutes"` // -1 = disabled, 0 = default (30), 5..1440 = interval in minutes
	IndexImages       bool   `json:"indexImages"`
	IndexAudio        bool   `json:"indexAudio"`
	IndexVideo        bool   `json:"indexVideo"`
	IndexDocs         bool   `json:"indexDocs"`
	MaxDocVisualPages int    `json:"maxDocVisualPages"`
}

// DefaultConfig returns the default Knowledge Graph configuration (offline local model by default).
func DefaultConfig() Config {
	return Config{
		Enabled:           false,
		EmbedMode:         EmbedModeLocal,
		Endpoint:          DefaultEndpoint,
		Model:             DefaultModel,
		Dimensions:        DefaultDimensions,
		EnableMCP:         false,
		MCPPort:           DefaultMCPPort,
		AutoSyncMinutes:   DefaultAutoSyncMinutes,
		IndexImages:       true,
		IndexAudio:        true,
		IndexVideo:        true,
		IndexDocs:         true,
		MaxDocVisualPages: DefaultMaxDocVisualPages,
	}
}

// NormalizeConfig fills missing defaults and bounds numeric values cleanly.
// Endpoint is intentionally preserved as "" when unset so private data is never sent to an external server by default.
func NormalizeConfig(cfg Config) Config {
	cfg.EmbedMode = strings.ToLower(strings.TrimSpace(cfg.EmbedMode))
	cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	if cfg.EmbedMode == EmbedModeRemote {
		cfg.EmbedMode = EmbedModeRemote
	} else {
		cfg.EmbedMode = EmbedModeLocal
	}
	cfg.LocalModelDir = strings.TrimSpace(cfg.LocalModelDir)
	cfg.Model = strings.TrimSpace(cfg.Model)
	if cfg.Model == "" {
		cfg.Model = DefaultModel
	}
	if cfg.EmbedMode == EmbedModeLocal {
		// 0.9B GGUF supports MRL dims 64..1024 (default 512).
		if cfg.Dimensions <= 0 || cfg.Dimensions > 1024 {
			cfg.Dimensions = DefaultDimensions
		}
	} else if cfg.Dimensions <= 0 || cfg.Dimensions > 2048 {
		cfg.Dimensions = DefaultDimensions
	}
	cfg.MCPToken = strings.TrimSpace(cfg.MCPToken)
	if cfg.MCPPort < 1024 || cfg.MCPPort > 65535 {
		cfg.MCPPort = DefaultMCPPort
	}
	switch {
	case cfg.AutoSyncMinutes < 0:
		cfg.AutoSyncMinutes = -1
	case cfg.AutoSyncMinutes == 0:
		cfg.AutoSyncMinutes = DefaultAutoSyncMinutes
	case cfg.AutoSyncMinutes < 5:
		cfg.AutoSyncMinutes = 5
	case cfg.AutoSyncMinutes > 1440:
		cfg.AutoSyncMinutes = 1440
	}
	if cfg.MaxDocVisualPages <= 0 || cfg.MaxDocVisualPages > 32 {
		cfg.MaxDocVisualPages = DefaultMaxDocVisualPages
	}
	return cfg
}
