package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestMultiPlatformIconAssets(t *testing.T) {
	// 1. macOS Dock icon: 1024x1024 RGBA with transparent outer HIG margin.
	macImg, err := png.Decode(bytes.NewReader(dockIconPNG))
	if err != nil {
		t.Fatalf("decode dockIconPNG: %v", err)
	}
	if b := macImg.Bounds(); b.Dx() != 1024 || b.Dy() != 1024 {
		t.Fatalf("dockIconPNG size = %dx%d, want 1024x1024", b.Dx(), b.Dy())
	}
	if _, _, _, a := macImg.At(0, 0).RGBA(); a != 0 {
		t.Fatalf("expected transparent corner on macOS HIG dock icon, got alpha=%d", a)
	}

	// 2. Windows/Linux runtime taskbar icon: 256x256 tight full-bleed tile (>= 90% span).
	tbImg, err := png.Decode(bytes.NewReader(taskbarIconPNG))
	if err != nil {
		t.Fatalf("decode taskbarIconPNG: %v", err)
	}
	tbBounds := tbImg.Bounds()
	if tbBounds.Dx() != 256 || tbBounds.Dy() != 256 {
		t.Fatalf("taskbarIconPNG size = %dx%d, want 256x256", tbBounds.Dx(), tbBounds.Dy())
	}
	minX, minY, maxX, maxY := 256, 256, -1, -1
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			if _, _, _, a := tbImg.At(x, y).RGBA(); a > 0 {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if spanX, spanY := maxX-minX+1, maxY-minY+1; spanX < 230 || spanY < 230 {
		t.Fatalf("taskbarIconPNG expected >=90%% full-bleed fill, got %dx%d", spanX, spanY)
	}

	// 3. Top Menu Bar / System Tray template icon: pure black (#000000) on transparent background.
	trayImg, err := png.Decode(bytes.NewReader(trayTemplateIconPNG))
	if err != nil {
		t.Fatalf("decode trayTemplateIconPNG: %v", err)
	}
	trB := trayImg.Bounds()
	if trB.Dx() != trB.Dy() || trB.Dx() < 32 {
		t.Fatalf("trayTemplateIconPNG expected square >=32px, got %dx%d", trB.Dx(), trB.Dy())
	}
	nonTransparent := 0
	transparent := 0
	for y := trB.Min.Y; y < trB.Max.Y; y++ {
		for x := trB.Min.X; x < trB.Max.X; x++ {
			c := color.NRGBAModel.Convert(trayImg.At(x, y)).(color.NRGBA)
			if c.A == 0 {
				transparent++
				continue
			}
			nonTransparent++
			if c.R != 0 || c.G != 0 || c.B != 0 {
				t.Fatalf("trayTemplateIconPNG pixel (%d,%d) must be pure black template ink, got RGB=(%d,%d,%d) A=%d", x, y, c.R, c.G, c.B, c.A)
			}
		}
	}
	if transparent == 0 || nonTransparent == 0 {
		t.Fatalf("trayTemplateIconPNG must contain both transparent background and black foreground (transparent=%d, fg=%d)", transparent, nonTransparent)
	}

	// 4. Windows multi-resolution .ico file: valid ICO directory with PNG payloads across 16..256px.
	icoPath := filepath.Join("resources", "icon-windows.ico")
	icoData, err := os.ReadFile(icoPath)
	if err != nil {
		t.Fatalf("read %s: %v", icoPath, err)
	}
	if len(icoData) < 6 || binary.LittleEndian.Uint16(icoData[0:2]) != 0 || binary.LittleEndian.Uint16(icoData[2:4]) != 1 {
		t.Fatalf("invalid ICO header in %s", icoPath)
	}
	count := int(binary.LittleEndian.Uint16(icoData[4:6]))
	if count < 7 {
		t.Fatalf("expected multi-size Windows ICO (>=7 sizes), got %d", count)
	}
	seenSizes := make(map[int]bool, count)
	for i := 0; i < count; i++ {
		ent := icoData[6+16*i : 6+16*(i+1)]
		sz := int(ent[0])
		if sz == 0 {
			sz = 256
		}
		dataLen := int(binary.LittleEndian.Uint32(ent[8:12]))
		dataOff := int(binary.LittleEndian.Uint32(ent[12:16]))
		if dataOff+dataLen > len(icoData) {
			t.Fatalf("ICO entry %d out of bounds", i)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(icoData[dataOff : dataOff+dataLen]))
		if err != nil {
			t.Fatalf("ICO entry %d (%dpx) invalid PNG payload: %v", i, sz, err)
		}
		if cfg.Width != sz || cfg.Height != sz {
			t.Fatalf("ICO entry %d claims %dpx but PNG is %dx%d", i, sz, cfg.Width, cfg.Height)
		}
		seenSizes[sz] = true
	}
	for _, req := range []int{16, 24, 32, 48, 256} {
		if !seenSizes[req] {
			t.Fatalf("Windows ICO missing required taskbar size %dpx (have %v)", req, seenSizes)
		}
	}

	// Verify runtime selector returns non-empty valid PNG.
	if _, _, err := image.Decode(bytes.NewReader(runtimeAppIconPNG())); err != nil {
		t.Fatalf("runtimeAppIconPNG decode failed: %v", err)
	}
}
