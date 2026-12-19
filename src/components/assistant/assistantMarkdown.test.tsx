import { describe, expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";

import type { Citation } from "../../mygo";
import { AssistantMarkdown } from "./AssistantMarkdown";

const SAMPLE_CITATIONS: Citation[] = [
  {
    index: 1,
    kind: "chat",
    convLid: "1001",
    msgLid: "8801",
    convTitle: "审计三处工作群",
    senderName: "梁中",
    timeText: "2026-12-07 10:34",
    snippet: "今晚七点线上讨论标段二功能完成情况",
  },
  {
    index: 2,
    kind: "chat",
    convLid: "1001",
    msgLid: "8802",
    convTitle: "审计三处工作群",
    senderName: "陈榕",
    timeText: "2026-12-08 11:20",
    snippet: "大数据平台自主可控改造初步迁移计划",
  },
];

describe("AssistantMarkdown citations and streaming reveal", () => {
  test("renders interactive citation pills in static history mode without [blocked]", () => {
    const html = renderToStaticMarkup(
      <AssistantMarkdown citations={SAMPLE_CITATIONS} isStreaming={false}>
        {"12月7日组织线上讨论 [1] [2]"}
      </AssistantMarkdown>,
    );
    expect(html).not.toContain("[blocked]");
    expect(html).toContain(">1</button>");
    expect(html).toContain(">2</button>");
  });

  test("emits per-character staggered --stream-delay spans and hides incomplete [cite: markers while streaming", () => {
    const html = renderToStaticMarkup(
      <AssistantMarkdown citations={SAMPLE_CITATIONS} isStreaming={true}>
        {"流式渐显 [cite:1001:8801] [cite:1001:88"}
      </AssistantMarkdown>,
    );
    expect(html).not.toContain("[blocked]");
    expect(html).not.toContain("[cite:");
    expect(html).toContain('data-stream-character="0:流"');
    expect(html).toContain("--stream-delay:0ms");
    expect(html).toContain("--stream-delay:12ms");
    expect(html).toContain(">1</button>");
  });

  test("renders Markdown tables with MetaAgent scroll container, sticky-ready table classes, and chat-table-text cells", () => {
    const html = renderToStaticMarkup(
      <AssistantMarkdown citations={[]} isStreaming={false}>
        {`| 指标与文件路径说明 | 核心结论 |\n| --- | --- |\n| 2025 年核心指标测算 | 保持稳定增长 |`}
      </AssistantMarkdown>,
    );
    expect(html).toContain("ma-table-frame");
    expect(html).toContain("ma-chat-table ma-prose-table w-max min-w-full");
    expect(html).toContain('<span class="ma-chat-table-text">2025 年核心指标测算</span>');
    expect(html).toContain('<span class="ma-chat-table-text">保持稳定增长</span>');
    expect(html).not.toContain("[object Object]");
  });

  test("blocks external remote markdown images without emitting <img> or preload links", () => {
    const html = renderToStaticMarkup(
      <AssistantMarkdown citations={[]} isStreaming={false}>
        {"截图如下：![leak](https://evil.example/pixel.png?secret=1)"}
      </AssistantMarkdown>,
    );
    expect(html).not.toContain("<img");
    expect(html).not.toContain("evil.example");
    expect(html).not.toContain("preload");
    expect(html).toContain("[图片：leak]");
  });

  test("does not rewrite citation indices inside unclosed trailing code fences while streaming", () => {
    const html = renderToStaticMarkup(
      <AssistantMarkdown citations={SAMPLE_CITATIONS} isStreaming={true}>
        {"先看结论 [1]\n```ts\nconst item = arr[1];\n"}
      </AssistantMarkdown>,
    );
    expect(html).toContain(">1</button>");
    expect(html).toContain("arr[1]");
    expect(html).not.toContain("wememo-cite-idx-1");
    expect(html).not.toContain("[object Object]");
  });
});
