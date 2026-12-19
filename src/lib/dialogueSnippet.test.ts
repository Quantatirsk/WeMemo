import { describe, expect, test } from "bun:test";
import { parseDialogueSnippet } from "./dialogueSnippet";

describe("parseDialogueSnippet", () => {
  test("splits legacy dot-joined multi-speaker dialogue into separate turns", () => {
    const turns = parseDialogueSnippet("钟丽勤: 彭老师吃饭了 · 彭志: ok啊");
    expect(turns).toEqual([
      { speaker: "钟丽勤", text: "彭老师吃饭了" },
      { speaker: "彭志", text: "ok啊" },
    ]);
  });

  test("splits legacy dialogue containing unnamed intermediate segments", () => {
    const turns = parseDialogueSnippet(
      "钟丽勤: [图片] · 彭老师，需要一个选中功能 · 钟丽勤: 目前只能单独一个算...",
    );
    expect(turns).toEqual([
      { speaker: "钟丽勤", text: "[图片]" },
      { speaker: "", text: "彭老师，需要一个选中功能" },
      { speaker: "钟丽勤", text: "目前只能单独一个算..." },
    ]);
  });

  test("parses newline-delimited turns cleanly", () => {
    const turns = parseDialogueSnippet("李琼: 验收材料已整理\n王飞进: 已阅，明早过一遍");
    expect(turns).toEqual([
      { speaker: "李琼", text: "验收材料已整理" },
      { speaker: "王飞进", text: "已阅，明早过一遍" },
    ]);
  });

  test("preserves non-dialogue asset and page labels without splitting", () => {
    expect(parseDialogueSnippet("聊天图片 · architecture.png")).toEqual([
      { speaker: "", text: "聊天图片 · architecture.png" },
    ]);
    expect(parseDialogueSnippet("第 2 页视觉扫描/图表内容 · report.pdf")).toEqual([
      { speaker: "", text: "第 2 页视觉扫描/图表内容 · report.pdf" },
    ]);
  });

  test("does not treat URLs or numeric timestamps as speaker names", () => {
    expect(parseDialogueSnippet("https://example.com · 15:30 开会")).toEqual([
      { speaker: "", text: "https://example.com · 15:30 开会" },
    ]);
  });
});
