package session

import (
	"context"
	"errors"

	"wememo/internal/kg"
	"wememo/internal/platform"
)

func (c *Controller) updateAppConfig(fn func(*platform.AppConfig)) error {
	c.configMu.Lock()
	defer c.configMu.Unlock()
	cfg := c.loadAppConfig()
	fn(&cfg)
	return c.saveAppConfig(cfg)
}

// KG returns the underlying Knowledge Graph Manager (nil-safe on all read/query methods),
// matching Engine() so callers cross Manager's deep interface directly without shallow forwarding wrappers.
func (c *Controller) KG() *kg.Manager {
	if c == nil {
		return nil
	}
	return c.kgMgr
}

// SaveKGConfig persists the updated KG configuration to config.json and applies it immediately.
// When MCP is enabled without an existing token, a persistent 256-bit Bearer token is minted once
// and saved into config.json (0600) so external agents stay connected across app restarts.
func (c *Controller) SaveKGConfig(ctx context.Context, cfg kg.Config) (kg.Status, error) {
	norm := platform.NormalizeKGConfig(cfg)
	if err := c.updateAppConfig(func(appCfg *platform.AppConfig) {
		if norm.MCPToken == "" && appCfg.KG != nil && appCfg.KG.MCPToken != "" {
			norm.MCPToken = appCfg.KG.MCPToken
		}
		if norm.EnableMCP && norm.MCPToken == "" {
			norm.MCPToken = kg.GenerateMCPToken()
		}
		appCfg.KG = &norm
	}); err != nil {
		return kg.Status{}, err
	}
	if c.kgMgr == nil {
		return kg.Status{State: "disabled", Config: norm}, nil
	}
	if err := c.kgMgr.Configure(ctx, norm); err != nil && !errors.Is(err, kg.ErrIndexMismatch) {
		return c.kgMgr.Status(ctx, false), err
	}
	return c.kgMgr.Status(ctx, true), nil
}

// RotateKGMCPToken mints a fresh 256-bit MCP Bearer token, persists it to config.json, and restarts the MCP gateway.
func (c *Controller) RotateKGMCPToken(ctx context.Context) (kg.Status, error) {
	var updated kg.Config
	if err := c.updateAppConfig(func(appCfg *platform.AppConfig) {
		kcfg := appCfg.EffectiveKG()
		kcfg.MCPToken = kg.GenerateMCPToken()
		appCfg.KG = &kcfg
		updated = kcfg
	}); err != nil {
		return kg.Status{}, err
	}
	if c.kgMgr == nil {
		return kg.Status{State: "disabled", Config: updated}, nil
	}
	if err := c.kgMgr.Configure(ctx, updated); err != nil && !errors.Is(err, kg.ErrIndexMismatch) {
		return c.kgMgr.Status(ctx, false), err
	}
	return c.kgMgr.Status(ctx, false), nil
}

// StartKGSync ensures KG is enabled in persisted config and launches an incremental or full sync job.
func (c *Controller) StartKGSync(ctx context.Context, fullRebuild bool) error {
	if c.kgMgr == nil {
		return errors.New("知识图谱管理器未初始化")
	}
	var needConfigure bool
	var kcfg kg.Config
	_ = c.updateAppConfig(func(appCfg *platform.AppConfig) {
		kcfg = appCfg.EffectiveKG()
		if !kcfg.Enabled {
			kcfg.Enabled = true
			appCfg.KG = &kcfg
			needConfigure = true
		}
	})
	if needConfigure {
		if err := c.kgMgr.Configure(ctx, kcfg); err != nil && !(fullRebuild && errors.Is(err, kg.ErrIndexMismatch)) {
			return err
		}
	}
	return c.kgMgr.StartSync(ctx, fullRebuild)
}

// ClearKGStore wipes the active profile's RelateDB graph, vector indexes, and derived caches
// without triggering an automatic rebuild (local AI model weights are preserved).
func (c *Controller) ClearKGStore(ctx context.Context) (kg.Status, error) {
	if c.kgMgr == nil {
		return kg.Status{}, errors.New("知识图谱管理器未初始化")
	}
	if err := c.kgMgr.ClearStore(ctx); err != nil {
		return c.kgMgr.Status(ctx, false), err
	}
	return c.kgMgr.Status(ctx, false), nil
}

// StartKGLocalInstall downloads the pinned llama-server runtime (Cloudflare R2) and
// WeMM-Embedding-Omni-0.9B-GGUF (ModelScope) with resumable progress events.
func (c *Controller) StartKGLocalInstall(ctx context.Context) error {
	if c.kgMgr == nil {
		return errors.New("知识图谱管理器未初始化")
	}
	return c.kgMgr.StartLocalAIInstall(ctx)
}

// CancelKGLocalInstall aborts an in-progress local AI runtime/model download (partial files stay resumable).
func (c *Controller) CancelKGLocalInstall() error {
	if c.kgMgr == nil {
		return nil
	}
	return c.kgMgr.CancelLocalAIInstall()
}

// ImportKGLocalModelDir validates a user-chosen offline directory containing WeMM-0.9B GGUF weights,
// persists EmbedMode="local" + LocalModelDir, and reloads the KG runtime.
func (c *Controller) ImportKGLocalModelDir(ctx context.Context, dir string) (kg.Status, error) {
	if c.kgMgr == nil {
		return kg.Status{}, errors.New("知识图谱管理器未初始化")
	}
	if _, _, _, err := kg.ValidateLocalModelDir(dir); err != nil {
		return c.kgMgr.Status(ctx, false), err
	}
	var updated kg.Config
	if err := c.updateAppConfig(func(appCfg *platform.AppConfig) {
		kcfg := appCfg.EffectiveKG()
		kcfg.EmbedMode = platform.KGEmbedModeLocal
		kcfg.LocalModelDir = dir
		kcfg.Enabled = true
		if kcfg.Dimensions <= 0 || kcfg.Dimensions > 1024 {
			kcfg.Dimensions = platform.DefaultKGDimensions
		}
		appCfg.KG = &kcfg
		updated = kcfg
	}); err != nil {
		return kg.Status{}, err
	}
	if err := c.kgMgr.Configure(ctx, updated); err != nil && !errors.Is(err, kg.ErrIndexMismatch) {
		return c.kgMgr.Status(ctx, false), err
	}
	return c.kgMgr.Status(ctx, false), nil
}

// ClearKGLocalAI stops the local llama-server, deletes WeMemo's private runtime (~25 MB),
// and optionally deletes the WeMM-0.9B-GGUF weights from the shared cache.
func (c *Controller) ClearKGLocalAI(ctx context.Context, deleteModel bool) (kg.Status, error) {
	if c.kgMgr == nil {
		return kg.Status{}, errors.New("知识图谱管理器未初始化")
	}
	if err := c.kgMgr.ClearLocalAI(deleteModel); err != nil {
		return c.kgMgr.Status(ctx, false), err
	}
	return c.kgMgr.Status(ctx, false), nil
}
