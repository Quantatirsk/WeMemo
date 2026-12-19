import {
  createModels,
  createProvider,
  InMemoryCredentialStore,
  type Api,
  type ApiKeyAuth,
  type AssistantMessage,
  type AssistantMessageEvent,
  type Context,
  type Model,
  type Models,
} from "@earendil-works/pi-ai";
import * as anthropicMessagesApi from "@earendil-works/pi-ai/api/anthropic-messages";
import * as openAICompletionsApi from "@earendil-works/pi-ai/api/openai-completions";
import type { LlmConfig } from "./types.ts";

/** Narrow LLM seam injected into runPiAgentTurn and compactTranscript (real Pi Models in prod, fake in tests). */
export interface LlmClient {
  readonly model: Model<Api>;
  streamSimple(
    context: Context,
    options: { signal?: AbortSignal; maxTokens?: number; reasoning?: "medium" },
  ): AsyncIterable<AssistantMessageEvent> & { result(): Promise<AssistantMessage> };
  completeSimple(
    context: Context,
    options: { signal?: AbortSignal; maxTokens?: number; cacheRetention?: "none" },
  ): Promise<AssistantMessage>;
}

const WEMEMO_PROVIDER_ID = "wememo-llm";

export function normalizeBaseUrl(raw: string, protocol: LlmConfig["protocol"]): string {
  const trimmed = raw.trim().replace(/\/+$/, "");
  if (!trimmed) return "";
  if (protocol === "anthropic-messages") {
    // @anthropic-ai/sdk automatically appends `/v1/messages`, so strip any trailing `/v1/messages` or `/v1`.
    if (/\/v1\/messages$/i.test(trimmed)) {
      return trimmed.replace(/\/v1\/messages$/i, "");
    }
    if (/\/v1$/i.test(trimmed)) {
      return trimmed.replace(/\/v1$/i, "");
    }
    return trimmed;
  }
  if (/\/chat\/completions$/i.test(trimmed)) {
    return trimmed.replace(/\/chat\/completions$/i, "");
  }
  try {
    const parsed = new URL(trimmed);
    // Only append `/v1` when the user entered a bare host URL without an explicit API path
    // (preserving custom paths like Gemini's `/v1beta/openai` or enterprise `/api/openai`).
    if (parsed.pathname === "" || parsed.pathname === "/") {
      return `${trimmed}/v1`;
    }
    return trimmed;
  } catch {
    if (!trimmed.endsWith("/v1") && !/\/v\d+$/.test(trimmed)) {
      return `${trimmed}/v1`;
    }
    return trimmed;
  }
}

const KNOWN_NON_REASONING_RE =
  /^(?:lfm3|gpt-(?:3\.5|4(?:\.1|$|-(?!5)|o))|claude-(?:2|3(?:[.-]5)?-(?:opus|sonnet|haiku)(?:-2024|$))|qwen(?:1\.5|2|2\.5)(?!.*qwq)|llama-?3(?:\.[0-3])?(?!.*reason)|mistral-(?:small|medium|large)(?!.*reason))/i;

function supportsReasoningModel(cfg: LlmConfig): boolean {
  if (typeof cfg.reasoning === "boolean") {
    return cfg.reasoning;
  }
  const id = cfg.model.trim();
  if (cfg.isLocal) {
    return !/^lfm3/i.test(id);
  }
  if (!id) return false;
  return !KNOWN_NON_REASONING_RE.test(id);
}

/**
 * Builds a Pi `Models` + `Model` instance for either local llama-server or
 * custom OpenAI / Anthropic-compatible intranet/cloud gateways
 * (modeled after MetaAgent's `packages/shared/src/llm/connection-provider.ts`).
 */
export async function createWeMemoLlm(cfg: LlmConfig): Promise<{
  models: Models;
  model: Model<Api>;
}> {
  const protocol = cfg.protocol === "anthropic-messages" ? "anthropic-messages" : "openai-completions";
  const baseUrl = normalizeBaseUrl(cfg.baseUrl, protocol);
  const apiKey = (cfg.apiKey ?? "").trim();

  const auth: ApiKeyAuth = {
    name: "API key",
    async login() {
      return { type: "api_key", key: apiKey || "not-needed" };
    },
    async resolve({ credential }) {
      const key = credential?.key?.trim() || apiKey;
      return {
        auth: { apiKey: key || "not-needed" },
        source: key ? "API key" : cfg.isLocal ? "local" : "none",
      };
    },
  };

  const contextWindow = cfg.contextWindow && cfg.contextWindow > 1024 ? cfg.contextWindow : 131072;
  const maxTokens = cfg.maxTokens && cfg.maxTokens > 256 ? cfg.maxTokens : 16384;
  const reasoning = supportsReasoningModel(cfg);

  const model: Model<typeof protocol> =
    protocol === "openai-completions"
      ? {
          id: cfg.model,
          name: cfg.model,
          api: "openai-completions",
          provider: WEMEMO_PROVIDER_ID,
          baseUrl,
          reasoning,
          input: ["text"],
          cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
          contextWindow,
          maxTokens,
          compat: {
            supportsStore: false,
            maxTokensField: "max_tokens",
            supportsReasoningEffort: !cfg.isLocal && reasoning,
            thinkingFormat: "openai",
          },
        }
      : {
          id: cfg.model,
          name: cfg.model,
          api: "anthropic-messages",
          provider: WEMEMO_PROVIDER_ID,
          baseUrl,
          reasoning,
          input: ["text"],
          cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
          contextWindow,
          maxTokens,
        };

  const provider = createProvider<typeof protocol>({
    id: WEMEMO_PROVIDER_ID,
    name: cfg.isLocal ? "本地离线模型" : "自定义兼容模型",
    baseUrl,
    auth: { apiKey: auth },
    models: [model],
    api: protocol === "anthropic-messages" ? anthropicMessagesApi : openAICompletionsApi,
  });

  const credentials = new InMemoryCredentialStore();
  await credentials.modify(WEMEMO_PROVIDER_ID, async () => ({
    type: "api_key",
    key: apiKey || "not-needed",
  }));

  const models = createModels({ credentials });
  models.setProvider(provider);

  return { models, model };
}

export async function createWeMemoLlmClient(cfg: LlmConfig): Promise<LlmClient> {
  const { models, model } = await createWeMemoLlm(cfg);
  return {
    model,
    streamSimple(context, options) {
      return models.streamSimple(model, context, options);
    },
    completeSimple(context, options) {
      return models.completeSimple(model, context, options);
    },
  };
}
