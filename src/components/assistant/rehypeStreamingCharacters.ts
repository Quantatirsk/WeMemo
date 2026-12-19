import type { Element, Root, RootContent } from "hast";

interface MinimalVFile {
  value: string | Uint8Array;
}

/**
 * Ported directly from MetaAgent `rehype-streaming-characters.ts`:
 * wraps text runs into stable offset-keyed grapheme runs so Streamdown renders
 * smooth per-character fade-in without replaying already-settled text.
 */
export function rehypeStreamingCharacters() {
  const segmenter = new Intl.Segmenter(undefined, { granularity: "grapheme" });
  const firstCharacter = (node: Element): string | undefined => {
    const keys = node.properties?.["data-stream-keys"] as string[] | undefined;
    if (keys) return keys.find((key) => key.slice(key.indexOf(":") + 1).trim());
    for (const child of node.children) {
      if (child.type !== "element" || ["ul", "ol"].includes(child.tagName)) continue;
      const key = firstCharacter(child);
      if (key) return key;
    }
    return undefined;
  };

  return (tree: Root, file: MinimalVFile) => {
    const source = String(file.value ?? "");
    const wrap = (parent: Root | Element) => {
      if (
        parent.type === "element" &&
        ["pre", "code", "svg", "math", "annotation", "a"].includes(parent.tagName)
      ) {
        return;
      }
      parent.children = parent.children.flatMap((child): RootContent[] => {
        if (child.type === "element") {
          wrap(child);
          return [child];
        }
        if (child.type !== "text" || !child.value.trim()) return [child];
        const position = child.position ?? parent.position;
        if (position?.start?.offset === undefined) return [child];
        let cursor = position.start.offset;
        const end = position.end?.offset ?? source.length;
        const keys = Array.from(segmenter.segment(child.value), ({ segment }) => {
          const found = source.indexOf(segment, cursor);
          const offset = found >= cursor && found < end ? found : cursor;
          cursor = offset + segment.length;
          return `${offset}:${segment}`;
        });
        return [
          {
            type: "element",
            tagName: "span",
            properties: { "data-stream-keys": keys },
            children: [child],
          },
        ];
      }) as typeof parent.children;

      if (parent.type === "element" && parent.tagName === "li") {
        parent.properties = parent.properties ?? {};
        parent.properties["data-stream-list"] = true;
        const first = firstCharacter(parent);
        if (first) parent.properties["data-stream-marker"] = first;
      }
    };
    wrap(tree);
  };
}
