import { describe, expect, test } from "bun:test";
import { classifyMediaOpenAction, normalizeMediaExt } from "./mediaDispatch";

describe("mediaDispatch", () => {
  test("normalizes extensions from explicit fileExt, fileName, or localPath", () => {
    expect(normalizeMediaExt({ fileExt: ".PDF" })).toBe("pdf");
    expect(normalizeMediaExt({ fileName: "架构方案_v2.DOCX" })).toBe("docx");
    expect(normalizeMediaExt({ localPath: "/tmp/cache/clip.Mp4" })).toBe("mp4");
  });

  test("routes images with mediaUrl to lightbox and falls back to system_file when lightbox unavailable", () => {
    const imgHit = {
      modality: "image",
      fileName: "diagram.png",
      localPath: "/cache/diagram.png",
      mediaUrl: "http://127.0.0.1:19999/media?tok=1",
      convLid: "10",
      msgLid: "99",
    };
    expect(classifyMediaOpenAction(imgHit, { canLightbox: true }).kind).toBe("lightbox");
    expect(classifyMediaOpenAction(imgHit, { canLightbox: false }).kind).toBe("system_file");
  });

  test("routes videos to video overlay and documents/other files to OS default application", () => {
    const vid = classifyMediaOpenAction(
      {
        modality: "video",
        fileName: "demo.mp4",
        localPath: "/cache/demo.mp4",
        mediaUrl: "http://127.0.0.1:19999/v.mp4",
        convLid: "1",
        msgLid: "2",
      },
      { canVideoOverlay: true },
    );
    expect(vid.kind).toBe("video");

    const doc = classifyMediaOpenAction({
      modality: "file",
      fileName: "整改报告.pdf",
      localPath: "/cache/整改报告.pdf",
      convLid: "1",
      msgLid: "3",
    });
    expect(doc).toEqual({
      kind: "system_file",
      target: {
        fileName: "整改报告.pdf",
        ext: "pdf",
        localPath: "/cache/整改报告.pdf",
        mediaUrl: "",
      },
    });
  });

  test("falls back to jump_message and flags uncached files", () => {
    const uncached = classifyMediaOpenAction({
      modality: "file",
      fileName: "远端未下载.xlsx",
      convLid: "7",
      msgLid: "42",
    });
    expect(uncached).toEqual({
      kind: "jump_message",
      convLid: "7",
      msgLid: "42",
      uncachedFile: true,
    });

    const plainText = classifyMediaOpenAction({
      modality: "text",
      convLid: "7",
      msgLid: "43",
    });
    expect(plainText).toEqual({
      kind: "jump_message",
      convLid: "7",
      msgLid: "43",
      uncachedFile: false,
    });
  });
});
