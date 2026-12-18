use std::collections::HashSet;
use std::env;
use std::fs;
use std::path::Path;
use std::process;
use std::sync::Arc;

use anydoc::{to_document, to_markdown_bytes, ConvertError, Format};
use base64::engine::general_purpose::STANDARD as B64;
use base64::Engine;
use serde::Serialize;
use sha2::{Digest, Sha256};

const MAX_FILE_BYTES: u64 = 32 * 1024 * 1024;
const MIN_ASSET_BYTES: usize = 15 * 1024;
const MAX_ASSET_BYTES: usize = 6 * 1024 * 1024;
const MAX_ASSETS: usize = 6;

#[derive(Serialize)]
struct AssetOut {
    id: String,
    #[serde(rename = "mediaType")]
    media_type: String,
    #[serde(rename = "sha256")]
    sha256: String,
    bytes: usize,
    data: String,
}

#[derive(Serialize)]
struct ExtractOutput {
    ok: bool,
    format: String,
    markdown: String,
    #[serde(rename = "pageCount")]
    page_count: usize,
    #[serde(rename = "ocrPages")]
    ocr_pages: Vec<u32>,
    assets: Vec<AssetOut>,
    #[serde(skip_serializing_if = "Option::is_none")]
    error: Option<String>,
}

fn format_name(fmt: Format) -> &'static str {
    match fmt {
        Format::Doc => "doc",
        Format::Docx => "docx",
        Format::Odt => "odt",
        Format::Pdf => "pdf",
        Format::Ppt => "ppt",
        Format::Pptx => "pptx",
        Format::Rtf => "rtf",
        Format::Epub => "epub",
        Format::Excel => "excel",
        Format::Ods => "ods",
        Format::Odp => "odp",
        Format::Csv => "csv",
    }
}

fn is_raster_image(media_type: &str) -> bool {
    matches!(
        media_type.to_ascii_lowercase().as_str(),
        "image/png" | "image/jpeg" | "image/jpg" | "image/webp" | "image/gif"
    )
}

fn slice_pdf_excluding_pages(raw: &[u8], ocr_pages: &[u32]) -> Result<Vec<u8>, String> {
    let mut doc = lopdf::Document::load_mem(raw).map_err(|e| format!("lopdf load: {e}"))?;
    let total = doc.get_pages().len();
    if ocr_pages.len() >= total {
        return Ok(Vec::new());
    }
    doc.delete_pages(ocr_pages);
    doc.prune_objects();
    let mut out = Vec::new();
    doc.save_to(&mut out).map_err(|e| format!("lopdf save: {e}"))?;
    Ok(out)
}

fn pdf_page_count(raw: &[u8]) -> usize {
    lopdf::Document::load_mem(raw)
        .map(|d| d.get_pages().len())
        .unwrap_or(0)
}

fn run(path: &Path) -> ExtractOutput {
    match fs::metadata(path) {
        Ok(meta) => {
            if meta.len() > MAX_FILE_BYTES {
                return ExtractOutput {
                    ok: false,
                    format: String::new(),
                    markdown: String::new(),
                    page_count: 0,
                    ocr_pages: vec![],
                    assets: vec![],
                    error: Some(format!("file exceeds 32 MiB limit ({} bytes)", meta.len())),
                };
            }
        }
        Err(e) => {
            return ExtractOutput {
                ok: false,
                format: String::new(),
                markdown: String::new(),
                page_count: 0,
                ocr_pages: vec![],
                assets: vec![],
                error: Some(format!("stat error: {e}")),
            };
        }
    }

    let raw = match fs::read(path) {
        Ok(b) => b,
        Err(e) => {
            return ExtractOutput {
                ok: false,
                format: String::new(),
                markdown: String::new(),
                page_count: 0,
                ocr_pages: vec![],
                assets: vec![],
                error: Some(format!("read error: {e}")),
            }
        }
    };

    let fmt = Format::from_bytes(&raw).or_else(|| Format::from_path(path));
    let Some(fmt) = fmt else {
        return ExtractOutput {
            ok: false,
            format: String::new(),
            markdown: String::new(),
            page_count: 0,
            ocr_pages: vec![],
            assets: vec![],
            error: Some("unsupported format".into()),
        };
    };

    let fmt_str = format_name(fmt).to_string();

    if fmt == Format::Pdf {
        match to_markdown_bytes(&raw, fmt) {
            Ok(md) => ExtractOutput {
                ok: true,
                format: fmt_str,
                markdown: md,
                page_count: pdf_page_count(&raw),
                ocr_pages: vec![],
                assets: vec![],
                error: None,
            },
            Err(ConvertError::NeedsOcr { pages, page_count }) => {
                let pc = page_count as usize;
                let mut md = String::new();
                if !pages.is_empty() && pages.len() < pc {
                    if let Ok(sliced) = slice_pdf_excluding_pages(&raw, &pages) {
                        if !sliced.is_empty() {
                            if let Ok(sliced_md) = to_markdown_bytes(&sliced, Format::Pdf) {
                                md = sliced_md;
                            }
                        }
                    }
                }
                ExtractOutput {
                    ok: true,
                    format: fmt_str,
                    markdown: md,
                    page_count: if pc > 0 { pc } else { pdf_page_count(&raw) },
                    ocr_pages: pages,
                    assets: vec![],
                    error: None,
                }
            }
            Err(e) => ExtractOutput {
                ok: false,
                format: fmt_str,
                markdown: String::new(),
                page_count: 0,
                ocr_pages: vec![],
                assets: vec![],
                error: Some(e.to_string()),
            },
        }
    } else {
        // Office / structured documents: extract Markdown + filtered embedded raster images!
        let md = match to_markdown_bytes(&raw, fmt) {
            Ok(m) => m,
            Err(e) => {
                return ExtractOutput {
                    ok: false,
                    format: fmt_str,
                    markdown: String::new(),
                    page_count: 0,
                    ocr_pages: vec![],
                    assets: vec![],
                    error: Some(e.to_string()),
                };
            }
        };

        let mut assets_out = Vec::new();
        // Skip the second archive parse when Markdown contains no image references (or for plain CSV).
        if fmt != Format::Csv && md.contains("![") {
            if let Ok(doc) = to_document(&raw, fmt) {
                let mut seen = HashSet::new();
                for asset in doc.assets {
                    if assets_out.len() >= MAX_ASSETS {
                        break;
                    }
                    if !is_raster_image(&asset.media_type) {
                        continue;
                    }
                    let len = asset.bytes.len();
                    if len < MIN_ASSET_BYTES || len > MAX_ASSET_BYTES {
                        continue;
                    }
                    let hash = format!("{:x}", Sha256::digest(&asset.bytes));
                    if !seen.insert(hash.clone()) {
                        continue;
                    }
                    assets_out.push(AssetOut {
                        id: asset.id.0.to_string(),
                        media_type: asset.media_type,
                        sha256: hash,
                        bytes: len,
                        data: B64.encode(&asset.bytes),
                    });
                }
            }
        }

        ExtractOutput {
            ok: true,
            format: fmt_str,
            markdown: md,
            page_count: 0,
            ocr_pages: vec![],
            assets: assets_out,
            error: None,
        }
    }
}

const MAX_PDF_RENDER_EDGE: f32 = 2048.0;

fn compute_safe_pdf_scale(page_w: f32, page_h: f32, dpi: f32) -> f32 {
    let safe_dpi = if dpi.is_finite() { dpi.clamp(48.0, 240.0) } else { 120.0 };
    let mut scale = safe_dpi / 72.0;
    let max_pt = page_w.max(page_h);
    if max_pt.is_finite() && max_pt > 0.0 {
        let max_scale = MAX_PDF_RENDER_EDGE / max_pt;
        if scale > max_scale {
            scale = max_scale;
        }
    }
    scale.max(0.05)
}

fn render_pdf_pages(pdf_path: &Path, pages_arg: &str, dpi: f32, out_dir: &Path) -> Result<usize, String> {
    let meta = fs::metadata(pdf_path).map_err(|e| format!("stat pdf: {e}"))?;
    if meta.len() > MAX_FILE_BYTES {
        return Err(format!("pdf exceeds 32 MiB limit ({} bytes)", meta.len()));
    }
    let raw = fs::read(pdf_path).map_err(|e| format!("read pdf: {e}"))?;
    let pdf = hayro::hayro_syntax::Pdf::new(Arc::new(raw))
        .map_err(|e| format!("parse pdf: {e:?}"))?;
    let all_pages = pdf.pages();
    let total = all_pages.len();
    let cache = hayro::RenderCache::new();
    let interp = hayro::hayro_interpret::InterpreterSettings::default();
    let rsettings = hayro::RenderSettings::default();
    fs::create_dir_all(out_dir).map_err(|e| format!("mkdir out_dir: {e}"))?;

    let mut rendered = 0usize;
    for tok in pages_arg.split(',') {
        let Ok(page_num) = tok.trim().parse::<usize>() else {
            continue;
        };
        if page_num == 0 || page_num > total {
            continue;
        }
        let page = &all_pages[page_num - 1];
        let (pw, ph) = page.render_dimensions();
        let scale = compute_safe_pdf_scale(pw, ph, dpi);
        let psettings = hayro::PixmapSettings {
            x_scale: scale,
            y_scale: scale,
            bg_color: hayro::vello_cpu::color::palette::css::WHITE,
        };
        let pixmap = hayro::render(page, &cache, &interp, &rsettings, &psettings);
        let w = pixmap.width() as u32;
        let h = pixmap.height() as u32;
        if w == 0 || h == 0 {
            continue;
        }
        let rgba = pixmap.data_as_u8_slice();
        let mut rgb = Vec::with_capacity((w as usize) * (h as usize) * 3);
        for px in rgba.chunks_exact(4) {
            rgb.push(px[0]);
            rgb.push(px[1]);
            rgb.push(px[2]);
        }
        let out_path = out_dir.join(format!("page_{page_num:04}.jpg"));
        let mut f = fs::File::create(&out_path).map_err(|e| format!("create jpg: {e}"))?;
        let mut enc = image::codecs::jpeg::JpegEncoder::new_with_quality(&mut f, 82);
        enc.encode(&rgb, w, h, image::ExtendedColorType::Rgb8)
            .map_err(|e| format!("encode jpg: {e}"))?;
        rendered += 1;
    }
    Ok(rendered)
}

fn main() {
    let args: Vec<String> = env::args().collect();
    if args.len() >= 2 && (args[1] == "--version" || args[1] == "-V") {
        println!("wememo-anydoc 0.2.0 (anydoc 0.2.5 + hayro 0.10)");
        return;
    }
    if args.len() >= 2 && args[1] == "--render-pdf" {
        if args.len() < 5 {
            eprintln!("usage: wememo-anydoc --render-pdf <pdf> <pages_csv> <out_dir> [dpi]");
            process::exit(2);
        }
        let dpi: f32 = args.get(5).and_then(|s| s.parse().ok()).unwrap_or(120.0);
        match render_pdf_pages(Path::new(&args[2]), &args[3], dpi, Path::new(&args[4])) {
            Ok(n) => {
                println!(r#"{{"ok":true,"rendered":{n}}}"#);
                return;
            }
            Err(e) => {
                eprintln!("{e}");
                process::exit(1);
            }
        }
    }
    if args.len() < 2 {
        eprintln!("usage: wememo-anydoc <file>");
        process::exit(2);
    }
    let out = run(Path::new(&args[1]));
    let json = serde_json::to_string(&out).unwrap_or_else(|e| {
        format!(r#"{{"ok":false,"format":"","markdown":"","pageCount":0,"ocrPages":[],"assets":[],"error":{:?}}}"#, e.to_string())
    });
    println!("{json}");
    if !out.ok {
        process::exit(1);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_compute_safe_pdf_scale_bounds() {
        // Normal A4 page (595 x 842 pt) at 120 DPI -> ~1403 px (< 2048 px cap)
        let s_a4 = compute_safe_pdf_scale(595.0, 842.0, 120.0);
        assert!((s_a4 - 120.0 / 72.0).abs() < 1e-4);

        // Huge blueprint page (10000 x 10000 pt) at 120 DPI must clamp longest edge <= 2048 px
        let s_huge = compute_safe_pdf_scale(10000.0, 10000.0, 120.0);
        assert!(10000.0 * s_huge <= MAX_PDF_RENDER_EDGE + 1.0);

        // NaN or Inf DPI falls back cleanly to 120 DPI
        let s_nan = compute_safe_pdf_scale(595.0, 842.0, f32::NAN);
        assert!((s_nan - 120.0 / 72.0).abs() < 1e-4);
        let s_inf = compute_safe_pdf_scale(595.0, 842.0, f32::INFINITY);
        assert!((s_inf - 120.0 / 72.0).abs() < 1e-4);
    }
}
