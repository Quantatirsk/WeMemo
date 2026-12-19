package mcpgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ToolInfo describes one tool advertised by the local read-only MCP endpoint.
type ToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// ProbeResp reports live Streamable HTTP MCP handshake & tool discovery results.
type ProbeResp struct {
	Reachable bool       `json:"reachable"`
	URL       string     `json:"url"`
	ReadOnly  bool       `json:"readOnly"`
	LatencyMs int64      `json:"latencyMs"`
	Tools     []ToolInfo `json:"tools"`
	Error     string     `json:"error,omitempty"`
}

// ProbeServer runs a live Streamable HTTP MCP JSON-RPC `initialize` + `tools/list` probe.
func ProbeServer(ctx context.Context, mcpURL, bearerToken string) ProbeResp {
	mcpURL = strings.TrimRight(strings.TrimSpace(mcpURL), "/")
	if mcpURL == "" {
		return ProbeResp{
			ReadOnly: true,
			Tools:    []ToolInfo{},
			Error:    "外部只读 MCP 服务未启动，请先开启「外部只读 MCP」开关并保存配置",
		}
	}

	httpClient := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
	}

	postRPC := func(payload map[string]any, sessionID string) (map[string]any, string, error) {
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, "", err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, mcpURL, bytes.NewReader(body))
		if err != nil {
			return nil, "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if bearerToken != "" {
			req.Header.Set("Authorization", "Bearer "+bearerToken)
		}
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, "", err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return nil, "", err
		}
		if resp.StatusCode >= 400 {
			return nil, "", fmt.Errorf("MCP HTTP %d: %s", resp.StatusCode, truncateRunes(strings.TrimSpace(string(raw)), 180))
		}
		sid := resp.Header.Get("Mcp-Session-Id")
		if sid == "" {
			sid = sessionID
		}
		parsed, err := parseMCPRPCBody(raw)
		if err != nil {
			return nil, sid, err
		}
		if errObj, hasErr := parsed["error"]; hasErr && errObj != nil {
			if em, ok := errObj.(map[string]any); ok {
				msg := strings.TrimSpace(asString(em["message"]))
				if msg == "" {
					msg = fmt.Sprintf("%v", errObj)
				}
				return nil, sid, fmt.Errorf("MCP JSON-RPC error (%d): %s", asInt(em["code"]), truncateRunes(msg, 180))
			}
			return nil, sid, fmt.Errorf("MCP JSON-RPC error: %v", errObj)
		}
		return parsed, sid, nil
	}

	t0 := time.Now()
	_, sid, err := postRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "wememo-probe", "version": "1.0.0"},
		},
	}, "")
	if err != nil {
		return ProbeResp{
			URL:       mcpURL,
			ReadOnly:  true,
			LatencyMs: time.Since(t0).Milliseconds(),
			Tools:     []ToolInfo{},
			Error:     err.Error(),
		}
	}

	toolsRes, _, err := postRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
		"params":  map[string]any{},
	}, sid)
	lat := time.Since(t0).Milliseconds()
	if err != nil {
		return ProbeResp{
			URL:       mcpURL,
			ReadOnly:  true,
			LatencyMs: lat,
			Tools:     []ToolInfo{},
			Error:     err.Error(),
		}
	}

	tools := make([]ToolInfo, 0)
	if result, ok := toolsRes["result"].(map[string]any); ok {
		if arr, ok := result["tools"].([]any); ok {
			for _, item := range arr {
				if mp, ok := item.(map[string]any); ok {
					tools = append(tools, ToolInfo{
						Name:        asString(mp["name"]),
						Description: truncateRunes(asString(mp["description"]), 140),
					})
				}
			}
		}
	}

	return ProbeResp{
		Reachable: true,
		URL:       mcpURL,
		ReadOnly:  true,
		LatencyMs: lat,
		Tools:     tools,
	}
}

func parseMCPRPCBody(raw []byte) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return map[string]any{}, nil
	}
	var direct map[string]any
	if err := json.Unmarshal(trimmed, &direct); err == nil {
		return direct, nil
	}
	for _, line := range strings.Split(string(trimmed), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "data:") {
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "" || payload == "[DONE]" {
				continue
			}
			var msg map[string]any
			if err := json.Unmarshal([]byte(payload), &msg); err == nil {
				return msg, nil
			}
		}
	}
	return nil, fmt.Errorf("无法解析 MCP 响应: %s", truncateRunes(string(trimmed), 120))
}

func asString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	default:
		return ""
	}
}

func asInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(t))
		return n
	default:
		return 0
	}
}

func asBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		b, _ := strconv.ParseBool(strings.TrimSpace(t))
		return b
	default:
		return false
	}
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}
