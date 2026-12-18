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
	if err := c.kgMgr.Configure(ctx, norm); err != nil {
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
	if err := c.kgMgr.Configure(ctx, updated); err != nil {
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
		if err := c.kgMgr.Configure(ctx, kcfg); err != nil {
			return err
		}
	}
	return c.kgMgr.StartSync(ctx, fullRebuild)
}
