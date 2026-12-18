const CONTROL_CHARS_RE = /[\u0000-\u001f\u007f]+/g;
const SAFE_EXTERNAL_URL_RE = /^(https?:|mailto:)/i;
const SAFE_HTTP_URL_RE = /^https?:/i;
const SAFE_DATA_IMAGE_RE = /^data:image\/(png|jpeg|gif|webp);base64,[a-z0-9+/=\s]+$/i;

const BLOCKED_TAGS_SELECTOR =
  "script, noscript, noembed, noframes, xmp, title, plaintext, iframe, object, embed, style, meta, base, link, svg, math, form, input, button, textarea, select, template";

const BLOCKED_ATTRS = new Set([
  "formaction",
  "action",
  "xlink:href",
  "srcdoc",
  "style",
  "srcset",
  "ping",
  "background",
]);

/**
 * Strips ASCII control characters and surrounding whitespace, and returns the
 * cleaned URL only when it uses an explicit http(s): or mailto: scheme.
 */
export function safeExternalUrl(raw?: string): string {
  if (!raw) return "";
  const cleaned = raw.replace(CONTROL_CHARS_RE, "").trim();
  if (!cleaned) return "";
  const compact = cleaned.replace(/\s+/g, "");
  if (!SAFE_EXTERNAL_URL_RE.test(cleaned) || !SAFE_EXTERNAL_URL_RE.test(compact)) {
    return "";
  }
  return cleaned;
}

function safeSrcUrl(raw: string, isImg: boolean): string {
  const cleaned = raw.replace(CONTROL_CHARS_RE, "").trim();
  if (!cleaned) return "";
  const compact = cleaned.replace(/\s+/g, "");
  if (SAFE_HTTP_URL_RE.test(cleaned) && SAFE_HTTP_URL_RE.test(compact)) {
    return cleaned;
  }
  if (isImg && SAFE_DATA_IMAGE_RE.test(cleaned)) {
    return cleaned;
  }
  return "";
}

/**
 * Parses untrusted HTML via DOMParser, strips active/dangerous tags and
 * attributes, validates URLs, hardens links, and fails closed to "".
 */
export function sanitizeHtml(rawHtml: string): string {
  if (!rawHtml) return "";
  try {
    const doc = new DOMParser().parseFromString(rawHtml, "text/html");
    doc.querySelectorAll(BLOCKED_TAGS_SELECTOR).forEach((el) => el.remove());

    doc.querySelectorAll("*").forEach((el) => {
      const isImg = el.tagName === "IMG";
      for (const attr of Array.from(el.attributes)) {
        const name = attr.name.toLowerCase();
        if (name.startsWith("on") || BLOCKED_ATTRS.has(name)) {
          el.removeAttribute(attr.name);
          continue;
        }
        if (name === "href") {
          const safe = safeExternalUrl(attr.value);
          if (safe) {
            el.setAttribute(attr.name, safe);
          } else {
            el.removeAttribute(attr.name);
          }
          continue;
        }
        if (name === "src" || name === "poster") {
          const safe = safeSrcUrl(attr.value, isImg || name === "poster");
          if (safe) {
            el.setAttribute(attr.name, safe);
          } else {
            el.removeAttribute(attr.name);
          }
        }
      }
      if (el.tagName === "A") {
        el.setAttribute("target", "_blank");
        el.setAttribute("rel", "noopener noreferrer");
      }
    });

    return doc.body.innerHTML;
  } catch {
    return "";
  }
}
