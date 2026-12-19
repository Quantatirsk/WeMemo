import { timingSafeEqual } from "node:crypto";
import { runPiAgentTurn } from "./agent-loop.ts";
import { createWeMemoLlm } from "./llm-provider.ts";
import type { LlmConfig, TurnEvent, TurnRequest } from "./types.ts";

const SSE_KEEPALIVE_INTERVAL_MS = 15_000;
const MAX_REQUEST_BODY_BYTES = 8 * 1024 * 1024;

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return Boolean(v) && typeof v === "object" && !Array.isArray(v);
}

export function isAuthorizedRequest(req: Request, expectedToken: string): boolean {
  const token = expectedToken.trim();
  // Fail closed when no auth token is configured so the local HTTP proxy can never run open.
  if (!token) return false;
  const auth = (req.headers.get("authorization") ?? "").trim();
  const prefix = "Bearer ";
  if (!auth.startsWith(prefix)) return false;
  const got = auth.slice(prefix.length).trim();
  const a = Buffer.from(got);
  const b = Buffer.from(token);
  if (a.length !== b.length) return false;
  return timingSafeEqual(a, b);
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json; charset=utf-8" },
  });
}

export function createAgentFetchHandler(
  authToken: string,
  opts?: { probeTimeoutMs?: number },
): (req: Request) => Promise<Response> {
  const activeTurns = new Map<string, AbortController>();
  const probeTimeoutMs = opts?.probeTimeoutMs ?? 15_000;

  async function handleProbe(req: Request): Promise<Response> {
    const started = Date.now();
    let raw: unknown;
    try {
      raw = await req.json();
    } catch {
      return jsonResponse({ ok: false, error: "无效的配置参数" }, 400);
    }
    if (!isPlainObject(raw)) {
      return jsonResponse({ ok: false, error: "无效的配置参数" }, 400);
    }
    const cfg = raw as unknown as LlmConfig;
    if (typeof cfg.baseUrl !== "string" || !cfg.baseUrl.trim() || typeof cfg.model !== "string" || !cfg.model.trim()) {
      return jsonResponse({ ok: false, error: "请填写服务地址和模型名称" }, 400);
    }
    try {
      const { models, model } = await createWeMemoLlm(cfg);
      const ac = new AbortController();
      let timedOut = false;
      const timer = setTimeout(() => {
        timedOut = true;
        ac.abort();
      }, probeTimeoutMs);
      const onReqAbort = () => ac.abort();
      req.signal.addEventListener("abort", onReqAbort, { once: true });
      try {
        const reply = await models.completeSimple(
          model,
          {
            systemPrompt: "Reply with OK only.",
            messages: [{ role: "user", content: "ping", timestamp: Date.now() }],
          },
          { signal: ac.signal, maxTokens: 16 },
        );
        if (reply.stopReason === "error" || reply.stopReason === "aborted") {
          return jsonResponse({
            ok: false,
            latencyMs: Date.now() - started,
            error:
              reply.stopReason === "aborted"
                ? timedOut
                  ? "连接模型服务超时，请检查地址与网络连通性"
                  : "连接测试已取消"
                : reply.errorMessage || "模型接口返回错误",
          });
        }
        return jsonResponse({
          ok: true,
          model: reply.responseModel || model.id,
          latencyMs: Date.now() - started,
        });
      } finally {
        clearTimeout(timer);
        req.signal.removeEventListener("abort", onReqAbort);
      }
    } catch (err) {
      return jsonResponse({
        ok: false,
        latencyMs: Date.now() - started,
        error: err instanceof Error ? err.message : String(err),
      });
    }
  }

  async function handleTurn(req: Request): Promise<Response> {
    let raw: unknown;
    try {
      raw = await req.json();
    } catch {
      return jsonResponse({ error: "invalid json body" }, 400);
    }
    if (!isPlainObject(raw)) {
      return jsonResponse({ error: "invalid json body" }, 400);
    }
    const payload = raw as unknown as TurnRequest;
    if (
      typeof payload.turnId !== "string" ||
      !payload.turnId.trim() ||
      typeof payload.userMessage !== "string" ||
      !payload.userMessage.trim() ||
      !isPlainObject(payload.mcp) ||
      typeof payload.mcp.url !== "string" ||
      !payload.mcp.url.trim() ||
      !isPlainObject(payload.llm) ||
      typeof payload.llm.baseUrl !== "string" ||
      !payload.llm.baseUrl.trim() ||
      typeof payload.llm.model !== "string" ||
      !payload.llm.model.trim()
    ) {
      return jsonResponse({ error: "missing required turn fields" }, 400);
    }

    const controller = new AbortController();
    const prevCtrl = activeTurns.get(payload.turnId);
    if (prevCtrl) {
      prevCtrl.abort();
    }
    activeTurns.set(payload.turnId, controller);

    const onReqAbort = () => controller.abort();
    req.signal.addEventListener("abort", onReqAbort, { once: true });

    const encoder = new TextEncoder();
    const keepaliveBytes = encoder.encode(": keepalive\n\n");
    let keepaliveTimer: ReturnType<typeof setInterval> | null = null;

    const cleanup = () => {
      if (keepaliveTimer) {
        clearInterval(keepaliveTimer);
        keepaliveTimer = null;
      }
      req.signal.removeEventListener("abort", onReqAbort);
      if (activeTurns.get(payload.turnId) === controller) {
        activeTurns.delete(payload.turnId);
      }
    };

    const stream = new ReadableStream<Uint8Array>({
      start(streamController) {
        let closed = false;
        const send = (ev: TurnEvent) => {
          if (closed) return;
          try {
            streamController.enqueue(encoder.encode(`data: ${JSON.stringify(ev)}\n\n`));
          } catch {
            closed = true;
            controller.abort();
          }
        };

        // Periodically emit SSE comments during long CPU prefill / compaction so Bun's 255s idleTimeout never trips.
        keepaliveTimer = setInterval(() => {
          if (closed) return;
          try {
            streamController.enqueue(keepaliveBytes);
          } catch {
            closed = true;
            controller.abort();
          }
        }, SSE_KEEPALIVE_INTERVAL_MS);

        void runPiAgentTurn(payload, send, controller.signal)
          .catch((err) => {
            send({
              type: "error",
              turnId: payload.turnId,
              error: err instanceof Error ? err.message : String(err),
            });
          })
          .finally(() => {
            cleanup();
            if (!closed) {
              closed = true;
              try {
                streamController.close();
              } catch {
                // already closed
              }
            }
          });
      },
      cancel() {
        controller.abort();
        cleanup();
      },
    });

    return new Response(stream, {
      status: 200,
      headers: {
        "Content-Type": "text/event-stream; charset=utf-8",
        "Cache-Control": "no-cache, no-transform",
        Connection: "keep-alive",
      },
    });
  }

  return async function fetchHandler(req: Request): Promise<Response> {
    const url = new URL(req.url);
    if (url.pathname === "/health" && req.method === "GET") {
      return jsonResponse({ ok: true, engine: "pi-ai", version: "0.1.0" });
    }
    if (!isAuthorizedRequest(req, authToken)) {
      return jsonResponse({ error: "unauthorized" }, 401);
    }
    if (url.pathname === "/v1/probe" && req.method === "POST") {
      return handleProbe(req);
    }
    if (url.pathname === "/v1/turns" && req.method === "POST") {
      return handleTurn(req);
    }
    const abortMatch = /^\/v1\/turns\/([^/]+)\/abort$/.exec(url.pathname);
    if (abortMatch && req.method === "POST") {
      let id: string;
      try {
        id = decodeURIComponent(abortMatch[1]!);
      } catch {
        return jsonResponse({ error: "invalid turn id encoding" }, 400);
      }
      const ctrl = activeTurns.get(id);
      if (ctrl) {
        ctrl.abort();
        activeTurns.delete(id);
      }
      return jsonResponse({ ok: true, aborted: Boolean(ctrl) });
    }
    return jsonResponse({ error: "not found" }, 404);
  };
}

if (import.meta.main) {
  const AUTH_TOKEN = (process.env.WEMEMO_AGENT_TOKEN ?? "").trim();
  const REQUESTED_PORT = Number(process.env.WEMEMO_AGENT_PORT ?? "0") || 0;
  const server = Bun.serve({
    hostname: "127.0.0.1",
    port: REQUESTED_PORT,
    idleTimeout: 255,
    maxRequestBodySize: MAX_REQUEST_BODY_BYTES,
    fetch: createAgentFetchHandler(AUTH_TOKEN),
  });

  // Signal exact ephemeral port to the parent Go supervisor.
  console.log(`WEMEMO_AGENT_READY ${JSON.stringify({ port: server.port })}`);
}
