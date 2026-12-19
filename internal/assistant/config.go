package assistant

import "strings"

// Persistent Pi Agent Assistant model modes, tiers, and protocols.
const (
	ModeLocal = "local"
	ModeCloud = "cloud"

	LocalTierDefault  = "lfm3-1.7b"
	LocalTierNanbeige = "nanbeige4.3-3b"
	LocalTierLight    = LocalTierDefault

	ProtocolOpenAI    = "openai-completions"
	ProtocolAnthropic = "anthropic-messages"
)

// Config stores persistent Pi Agent chat LLM settings (local offline GGUF or custom cloud/intranet endpoint).
type Config struct {
	Mode           string `json:"mode,omitempty"`           // "local" (default) | "cloud"
	LocalModelTier string `json:"localModelTier,omitempty"` // "lfm3-1.7b" (default) | "nanbeige4.3-3b"
	LocalModelDir  string `json:"localModelDir,omitempty"`  // optional custom offline folder holding *.gguf
	CloudProtocol  string `json:"cloudProtocol,omitempty"`  // "openai-completions" (default) | "anthropic-messages"
	CloudBaseURL   string `json:"cloudBaseUrl,omitempty"`
	CloudAPIKey    string `json:"cloudApiKey,omitempty"`
	CloudModel     string `json:"cloudModel,omitempty"`
}

// DefaultConfig returns the default Assistant configuration (local offline LFM3-1.7B-Q6_K by default).
func DefaultConfig() Config {
	return Config{
		Mode:           ModeLocal,
		LocalModelTier: LocalTierDefault,
		CloudProtocol:  ProtocolOpenAI,
	}
}

// NormalizeConfig validates and fills defaults for Assistant Config.
func NormalizeConfig(cfg Config) Config {
	cfg.Mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfg.Mode != ModeCloud {
		cfg.Mode = ModeLocal
	}
	cfg.LocalModelTier = strings.ToLower(strings.TrimSpace(cfg.LocalModelTier))
	if cfg.LocalModelTier != LocalTierDefault && cfg.LocalModelTier != LocalTierNanbeige {
		cfg.LocalModelTier = LocalTierDefault
	}
	cfg.LocalModelDir = strings.TrimSpace(cfg.LocalModelDir)
	cfg.CloudProtocol = strings.ToLower(strings.TrimSpace(cfg.CloudProtocol))
	if cfg.CloudProtocol != ProtocolAnthropic {
		cfg.CloudProtocol = ProtocolOpenAI
	}
	cfg.CloudBaseURL = strings.TrimRight(strings.TrimSpace(cfg.CloudBaseURL), "/")
	cfg.CloudAPIKey = strings.TrimSpace(cfg.CloudAPIKey)
	cfg.CloudModel = strings.TrimSpace(cfg.CloudModel)
	return cfg
}
