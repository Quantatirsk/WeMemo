import type { Tool as PiTool } from "@earendil-works/pi-ai";
import {
  limitMcpContent,
  McpClient,
  McpSessionExpiredError,
  normalizeMcpInputSchema,
  StreamableHttpTransport,
  toMcpModelContent,
  type CallToolResult,
  type Tool as McpTool,
} from "@earendil-works/pi-mcp";
import type { McpConfig } from "./types.ts";

const MCP_REQUEST_TIMEOUT_MS = 45_000;

/** Narrow read-only tool session seam injected into runPiAgentTurn. */
export interface ToolSession {
  connect(signal?: AbortSignal): Promise<void>;
  getPiTools(): PiTool[];
  callTool(
    name: string,
    args: Record<string, unknown>,
    signal?: AbortSignal,
  ): Promise<{ text: string; rawText: string; isError: boolean }>;
  close(): Promise<void>;
}

/**
 * Pure read-only MCP session built directly on `@earendil-works/pi-mcp`
 * (modeled after MetaAgent's `packages/pi-agent-server/src/mcp-host.ts`).
 *
 * Connects EXCLUSIVELY to WeMemo's authenticated local Streamable HTTP MCP gateway
 * and defensively filters out any tool explicitly marked non-read-only.
 */
export class WeMemoMcpSession implements ToolSession {
  private readonly cfg: McpConfig;
  private client?: McpClient;
  private toolsCache: McpTool[] = [];

  constructor(cfg: McpConfig) {
    this.cfg = cfg;
  }

  async connect(signal?: AbortSignal): Promise<void> {
    signal?.throwIfAborted();
    if (this.client?.connectionState === "connected") return;
    await this.close();

    const transport = new StreamableHttpTransport({
      url: this.cfg.url,
      headers: {
        Authorization: `Bearer ${this.cfg.token}`,
      },
      openGetStream: false,
    });

    const client = new McpClient({
      name: "wememo-pi-agent",
      version: "0.1.0",
      requestTimeoutMs: MCP_REQUEST_TIMEOUT_MS,
      connectTimeoutMs: 10_000,
    });

    await client.connect(transport);
    try {
      signal?.throwIfAborted();
      const rawTools = await client.listTools({ signal });
      // Defense-in-depth: strictly allow read-only tools (reject destructive/write tools if ever advertised).
      this.toolsCache = rawTools.filter((tool) => {
        if (tool.annotations?.destructiveHint === true) return false;
        if (tool.annotations?.readOnlyHint === false) return false;
        return true;
      });
      this.client = client;
    } catch (err) {
      await client.close().catch(() => undefined);
      throw err;
    }
  }

  getPiTools(): PiTool[] {
    return this.toolsCache.map((tool) => ({
      name: tool.name,
      description: tool.description ?? `WeMemo read-only tool: ${tool.name}`,
      parameters: normalizeMcpInputSchema(tool.inputSchema) as object,
    }));
  }

  async callTool(
    name: string,
    args: Record<string, unknown>,
    signal?: AbortSignal,
  ): Promise<{ text: string; rawText: string; isError: boolean }> {
    const allowed = this.toolsCache.some((t) => t.name === name);
    if (!allowed) {
      const msg = `Tool "${name}" is not available on the read-only WeMemo MCP server.`;
      return { text: msg, rawText: msg, isError: true };
    }

    for (let attempt = 1; attempt <= 2; attempt++) {
      signal?.throwIfAborted();
      if (!this.client || this.client.connectionState !== "connected") {
        await this.connect(signal);
      }
      try {
        const res: CallToolResult = await this.client!.callTool(name, args, {
          signal,
          timeoutMs: MCP_REQUEST_TIMEOUT_MS,
        });
        const modelContent = await toMcpModelContent("wememo", res);
        // Preserve full un-truncated JSON for CitationRegistry before applying the 20 KiB model cap.
        let rawText = "";
        if (res.structuredContent && typeof res.structuredContent === "object") {
          rawText = JSON.stringify(res.structuredContent);
        } else {
          rawText = modelContent
            .filter((b): b is { type: "text"; text: string } => b.type === "text" && Boolean(b.text))
            .map((b) => b.text)
            .join("\n")
            .trim();
        }
        const limited = await limitMcpContent(modelContent);
        const textParts: string[] = [];
        for (const block of limited.content) {
          if (block.type === "text" && block.text) {
            textParts.push(block.text);
          }
        }
        const modelText = textParts.join("\n").trim() || "{}";
        return {
          text: modelText,
          rawText: rawText || modelText,
          isError: Boolean(res.isError),
        };
      } catch (err) {
        if (signal?.aborted) {
          throw err;
        }
        if (err instanceof McpSessionExpiredError && attempt === 1) {
          await this.close();
          continue;
        }
        throw err;
      }
    }

    const failMsg = "MCP call failed after session retry.";
    return { text: failMsg, rawText: failMsg, isError: true };
  }

  async close(): Promise<void> {
    const c = this.client;
    this.client = undefined;
    if (c) {
      await c.close().catch(() => undefined);
    }
  }
}
