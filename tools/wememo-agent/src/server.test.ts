import { describe, expect, test } from "bun:test";
import { createWeMemoLlm, normalizeBaseUrl } from "./llm-provider.ts";
import { createAgentFetchHandler, isAuthorizedRequest } from "./server.ts";

describe("sidecar auth and HTTP request validation", () => {
  test("isAuthorizedRequest fails closed when expected token is empty", () => {
    const req = new Request("http://127.0.0.1/v1/probe", {
      headers: { Authorization: "Bearer anything" },
    });
    expect(isAuthorizedRequest(req, "")).toBe(false);
    expect(isAuthorizedRequest(req, "   ")).toBe(false);
    expect(isAuthorizedRequest(req, "secret")).toBe(false);

    const valid = new Request("http://127.0.0.1/v1/probe", {
      headers: { Authorization: "Bearer secret" },
    });
    expect(isAuthorizedRequest(valid, "secret")).toBe(true);
  });

  test("rejects null JSON bodies and malformed abort URLs cleanly with 400", async () => {
    const handler = createAgentFetchHandler("tok-1");
    const authHeaders = {
      Authorization: "Bearer tok-1",
      "Content-Type": "application/json",
    };

    const probeNull = await handler(
      new Request("http://127.0.0.1/v1/probe", {
        method: "POST",
        headers: authHeaders,
        body: "null",
      }),
    );
    expect(probeNull.status).toBe(400);

    const turnNull = await handler(
      new Request("http://127.0.0.1/v1/turns", {
        method: "POST",
        headers: authHeaders,
        body: "null",
      }),
    );
    expect(turnNull.status).toBe(400);

    const badAbort = await handler(
      new Request("http://127.0.0.1/v1/turns/%E0%A4%A/abort", {
        method: "POST",
        headers: { Authorization: "Bearer tok-1" },
      }),
    );
    expect(badAbort.status).toBe(400);
  });

  test("/v1/probe reports ok:false when upstream stalls past timeout", async () => {
    const hangingServer = Bun.serve({
      hostname: "127.0.0.1",
      port: 0,
      fetch() {
        return new Promise<Response>(() => {
          // Intentionally never resolves to simulate a dead/blackholed endpoint.
        });
      },
    });
    try {
      const handler = createAgentFetchHandler("tok-timeout", { probeTimeoutMs: 120 });
      const res = await handler(
        new Request("http://127.0.0.1/v1/probe", {
          method: "POST",
          headers: {
            Authorization: "Bearer tok-timeout",
            "Content-Type": "application/json",
          },
          body: JSON.stringify({
            protocol: "openai-completions",
            baseUrl: `http://127.0.0.1:${hangingServer.port}/v1`,
            model: "gpt-4.1",
            apiKey: "sk-test",
            isLocal: false,
          }),
        }),
      );
      expect(res.status).toBe(200);
      const data = (await res.json()) as { ok: boolean; error?: string };
      expect(data.ok).toBe(false);
      expect(data.error).toContain("超时");
    } finally {
      hangingServer.stop(true);
    }
  });
});

describe("normalizeBaseUrl and reasoning capability detection", () => {
  test("normalizes Anthropic and OpenAI-compatible base URLs accurately", () => {
    expect(normalizeBaseUrl("https://api.anthropic.com/v1", "anthropic-messages")).toBe(
      "https://api.anthropic.com",
    );
    expect(normalizeBaseUrl("https://proxy.corp.local/v1/messages/", "anthropic-messages")).toBe(
      "https://proxy.corp.local",
    );
    expect(normalizeBaseUrl("https://proxy.corp.local/anthropic/v1", "anthropic-messages")).toBe(
      "https://proxy.corp.local/anthropic",
    );

    expect(normalizeBaseUrl("https://api.openai.com", "openai-completions")).toBe(
      "https://api.openai.com/v1",
    );
    expect(
      normalizeBaseUrl("https://generativelanguage.googleapis.com/v1beta/openai", "openai-completions"),
    ).toBe("https://generativelanguage.googleapis.com/v1beta/openai");
    expect(
      normalizeBaseUrl("https://gateway.corp.local/api/openai/chat/completions", "openai-completions"),
    ).toBe("https://gateway.corp.local/api/openai");
  });

  test("marks known non-reasoning models as reasoning=false and reasoning models as true", async () => {
    const c35 = await createWeMemoLlm({
      protocol: "anthropic-messages",
      baseUrl: "https://api.anthropic.com",
      model: "claude-3-5-sonnet-20241022",
      apiKey: "k",
      isLocal: false,
    });
    expect(c35.model.reasoning).toBe(false);

    const g41 = await createWeMemoLlm({
      protocol: "openai-completions",
      baseUrl: "https://api.openai.com",
      model: "gpt-4.1",
      apiKey: "k",
      isLocal: false,
    });
    expect(g41.model.reasoning).toBe(false);

    const c37 = await createWeMemoLlm({
      protocol: "anthropic-messages",
      baseUrl: "https://api.anthropic.com",
      model: "claude-3-7-sonnet-20250219",
      apiKey: "k",
      isLocal: false,
    });
    expect(c37.model.reasoning).toBe(true);
  });
});
