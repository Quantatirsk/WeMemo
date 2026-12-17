/**
 * Smart multi-encoding text decoder that prevents Chinese mojibake across
 * UTF-8 (with or without BOM), UTF-16LE/BE, GB18030/GBK/GB2312, and Big5.
 */

export interface DecodedTextResult {
  text: string;
  encoding: string;
}

/**
 * Slices a large text/CSV buffer on a safe ASCII newline boundary so preview
 * never truncates a multi-byte UTF-8 or GB18030 character in half.
 */
export function sliceAtNewline(buf: Uint8Array, maxBytes: number): { slice: Uint8Array; truncated: boolean } {
  if (buf.byteLength <= maxBytes) {
    return { slice: buf, truncated: false };
  }
  // Search backwards from maxBytes for '\n' (0x0A) — safe in UTF-8 and GB18030 (0x0A never appears as a trailing byte).
  for (let i = maxBytes; i > Math.max(0, maxBytes - 16384); i--) {
    if (buf[i] === 0x0a) {
      return { slice: buf.subarray(0, i + 1), truncated: true };
    }
  }
  return { slice: buf.subarray(0, maxBytes), truncated: true };
}

function detectBomlessUtf16(buf: Uint8Array): "utf-16le" | "utf-16be" | null {
  const sampleLen = Math.min(buf.byteLength, 4096);
  if (sampleLen < 8 || sampleLen % 2 !== 0) return null;
  let evenNulls = 0;
  let oddNulls = 0;
  const pairs = Math.floor(sampleLen / 2);
  for (let i = 0; i < sampleLen; i += 2) {
    if (buf[i] === 0) evenNulls++;
    if (buf[i + 1] === 0) oddNulls++;
  }
  if (oddNulls / pairs > 0.3 && evenNulls / pairs < 0.05) return "utf-16le";
  if (evenNulls / pairs > 0.3 && oddNulls / pairs < 0.05) return "utf-16be";
  return null;
}

export function decodeSmartText(buf: Uint8Array): DecodedTextResult {
  if (buf.byteLength === 0) return { text: "", encoding: "UTF-8" };

  // 1. Explicit BOM checks
  if (buf.byteLength >= 3 && buf[0] === 0xef && buf[1] === 0xbb && buf[2] === 0xbf) {
    return {
      text: new TextDecoder("utf-8").decode(buf.subarray(3)),
      encoding: "UTF-8",
    };
  }
  if (buf.byteLength >= 2 && buf[0] === 0xff && buf[1] === 0xfe) {
    return {
      text: new TextDecoder("utf-16le").decode(buf.subarray(2)),
      encoding: "UTF-16LE",
    };
  }
  if (buf.byteLength >= 2 && buf[0] === 0xfe && buf[1] === 0xff) {
    return {
      text: new TextDecoder("utf-16be").decode(buf.subarray(2)),
      encoding: "UTF-16BE",
    };
  }

  // 2. BOM-less UTF-16 heuristic
  const bomless16 = detectBomlessUtf16(buf);
  if (bomless16) {
    return {
      text: new TextDecoder(bomless16).decode(buf),
      encoding: bomless16.toUpperCase(),
    };
  }

  // 3. Strict UTF-8 (fast path for all modern UTF-8 files)
  try {
    return {
      text: new TextDecoder("utf-8", { fatal: true }).decode(buf),
      encoding: "UTF-8",
    };
  } catch {
    // Fall through to legacy Chinese encodings
  }

  // 4. Strict GB18030 (superset of GB2312 & GBK — covers Chinese Windows/OA/ERP exports)
  try {
    return {
      text: new TextDecoder("gb18030", { fatal: true }).decode(buf),
      encoding: "GB18030",
    };
  } catch {
    // Fall through
  }

  // 5. Strict Big5 (Traditional Chinese)
  try {
    return {
      text: new TextDecoder("big5", { fatal: true }).decode(buf),
      encoding: "Big5",
    };
  } catch {
    // Fall through
  }

  // 6. Non-fatal GB18030 fallback (better than UTF-8 replacement boxes for mostly-GBK files with 1-2 bad bytes)
  try {
    return {
      text: new TextDecoder("gb18030", { fatal: false }).decode(buf),
      encoding: "GB18030",
    };
  } catch {
    return {
      text: new TextDecoder("utf-8", { fatal: false }).decode(buf),
      encoding: "UTF-8",
    };
  }
}
