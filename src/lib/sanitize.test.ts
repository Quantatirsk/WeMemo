import { describe, expect, test } from "bun:test";
import { safeExternalUrl, sanitizeHtml } from "./sanitize";

interface FakeEl {
  tagName: string;
  text: string;
  attrs: Map<string, string>;
  removed: boolean;
  readonly attributes: { name: string; value: string }[];
  remove: () => void;
  removeAttribute: (name: string) => void;
  setAttribute: (name: string, value: string) => void;
}

function makeEl(tag: string, attrs: Record<string, string> = {}, text = ""): FakeEl {
  const map = new Map<string, string>(Object.entries(attrs));
  const el: FakeEl = {
    tagName: tag.toUpperCase(),
    text,
    attrs: map,
    removed: false,
    get attributes() {
      return Array.from(map.entries()).map(([name, value]) => ({ name, value }));
    },
    remove() {
      el.removed = true;
    },
    removeAttribute(name: string) {
      map.delete(name);
    },
    setAttribute(name: string, value: string) {
      map.set(name, value);
    },
  };
  return el;
}

describe("sanitize security helpers", () => {
  test("safeExternalUrl allows only http(s) and mailto", () => {
    expect(safeExternalUrl("https://example.com/a")).toBe("https://example.com/a");
    expect(safeExternalUrl("mailto:test@example.com")).toBe("mailto:test@example.com");
    expect(safeExternalUrl("javascript:alert(1)")).toBe("");
    expect(safeExternalUrl("java\x00script:alert(1)")).toBe("");
    expect(safeExternalUrl("data:text/html,<script>alert(1)</script>")).toBe("");
  });

  test("sanitizeHtml fails closed when DOMParser is absent", () => {
    const prev = (globalThis as { DOMParser?: unknown }).DOMParser;
    (globalThis as { DOMParser?: unknown }).DOMParser = undefined;
    try {
      expect(sanitizeHtml("<p>hello</p>")).toBe("");
    } finally {
      (globalThis as { DOMParser?: unknown }).DOMParser = prev;
    }
  });

  test("sanitizeHtml preserves safe content while stripping blocked tags, event handlers, and unsafe URLs", () => {
    const pEl = makeEl("p", { onclick: "alert(1)", style: "color:red" }, "hello");
    const noscriptEl = makeEl("noscript", {}, "<img src=x onerror=alert(1)>");
    const goodLink = makeEl("a", { href: "https://example.com/doc" }, "safe");
    const badLink = makeEl("a", { href: "javascript:alert(1)" }, "evil");
    const badImg = makeEl("img", { src: "javascript:alert(1)", onerror: "alert(1)" });
    const goodImg = makeEl("img", { src: "https://example.com/a.png" });
    const all = [pEl, noscriptEl, goodLink, badLink, badImg, goodImg];

    const prev = (globalThis as { DOMParser?: unknown }).DOMParser;
    (globalThis as { DOMParser?: unknown }).DOMParser = class MockDOMParser {
      parseFromString() {
        return {
          querySelectorAll(sel: string) {
            if (sel === "*") return all.filter((el) => !el.removed);
            const blocked = new Set(sel.split(",").map((s) => s.trim().toUpperCase()));
            return all.filter((el) => !el.removed && blocked.has(el.tagName));
          },
          body: {
            get innerHTML() {
              return all
                .filter((el) => !el.removed)
                .map((el) => {
                  const attrStr = Array.from(el.attrs.entries())
                    .map(([k, v]) => ` ${k}="${v}"`)
                    .join("");
                  return `<${el.tagName.toLowerCase()}${attrStr}>${el.text}</${el.tagName.toLowerCase()}>`;
                })
                .join("");
            },
          },
        };
      }
    };

    try {
      const out = sanitizeHtml("<p>hello</p><noscript>...</noscript>");
      expect(out).toContain("<p>hello</p>");
      expect(out).not.toContain("noscript");
      expect(out).not.toContain("onclick");
      expect(out).not.toContain("onerror");
      expect(out).not.toContain("style=");
      expect(out).not.toContain("javascript:");
      expect(out).toContain('href="https://example.com/doc"');
      expect(out).toContain('rel="noopener noreferrer"');
      expect(out).toContain('src="https://example.com/a.png"');
    } finally {
      (globalThis as { DOMParser?: unknown }).DOMParser = prev;
    }
  });
});
