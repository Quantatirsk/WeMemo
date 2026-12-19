package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wememo/internal/crypto"
	"wememo/internal/openexport"
	"wememo/internal/platform"
	"wememo/internal/session"
)

func runCLIDoctor(sourceRoot string, targetPID int) int {
	env := session.InspectEnvironment(sourceRoot, targetPID)
	if env.DiscoverErr != nil {
		fmt.Printf("数据目录检测：未发现（%v）\n", env.DiscoverErr)
	} else {
		fmt.Printf("数据目录检测：✅ %s\n", env.Layout.WeComRoot)
		if summary := session.FormatProfileCandidatesSummary(env.Layout); summary != "" {
			fmt.Print(summary)
		} else if env.Layout.ProfileDir != "" {
			fmt.Printf("当前账号目录：%s\n", env.Layout.ProfileDir)
		}
	}
	fmt.Print(session.FormatDoctorReport(env.Doctor))
	return 0
}

func runCLIKeyStatus(sourceRoot string, targetPID int) int {
	env := session.InspectEnvironment(sourceRoot, targetPID)
	if env.DiscoverErr != nil {
		fmt.Fprintf(os.Stderr, "未检测到三峡行云数据目录：%v\n", env.DiscoverErr)
		return 1
	}
	fmt.Printf("数据根目录：%s\n", env.Layout.WeComRoot)
	fmt.Printf("密钥缓存路径：%s\n", crypto.KeyStorePath())
	fmt.Printf("加密库命中状态：%d / %d（共发现 %d 个本地数据库）\n", len(env.CachedKeys), len(env.EncryptedDBs), len(env.AllDBs))
	for _, p := range env.AllDBs {
		if crypto.IsPlaintextSQLite(p) {
			fmt.Printf("  ✅ %s (plaintext)\n", p)
			continue
		}
		if ctx, ok := env.CachedKeys[p]; ok {
			fmt.Printf("  ✅ %s (alg=%s)\n", p, ctx.Alg)
		} else {
			fmt.Printf("  ❌ %s (未命中密钥)\n", p)
		}
	}
	return 0
}

func runCLIKeyExtract(sourceRoot, keysOut string, targetPID int) int {
	res := session.ExtractKeys(sourceRoot, keysOut, targetPID, nil)
	if res.Layout == nil {
		fmt.Fprintf(os.Stderr, "未检测到三峡行云数据目录：%v\n", res.Err)
		return 1
	}
	fmt.Printf("数据根目录：%s（共 %d 个数据库，其中 %d 个加密库）\n", res.Layout.WeComRoot, res.TotalDBs, res.Total)
	if res.AllPlaintext {
		fmt.Println("所有数据库均为明文 SQLite，无需提取密钥。")
		return 0
	}
	fmt.Printf("匹配结果：%d / %d\n", res.Matched, res.Total)
	if res.Message != "" {
		fmt.Println(res.Message)
	}
	if !res.OK {
		return 1
	}
	fmt.Printf("密钥已缓存至：%s\n", res.KeyStorePath)
	if strings.TrimSpace(keysOut) != "" {
		if res.Err != nil {
			fmt.Fprintf(os.Stderr, "导出便携 keys.json 失败：%v\n", res.Err)
			return 1
		}
		fmt.Printf("便携密钥文件已写出：%s\n", keysOut)
	}
	return 0
}

func runCLIExportHTML(ctx context.Context, req session.HeadlessExportRequest) int {
	start := time.Now()
	lastPct := -1
	lastStage := ""
	manifest, targetDir, err := session.RunHeadlessHTMLExport(ctx, req, func(p openexport.OpenExportProgress) {
		if p.Stage != lastStage || p.Percent != lastPct {
			lastStage = p.Stage
			lastPct = p.Percent
			fmt.Printf("[%3d%%] %s：%s\n", p.Percent, p.StageLabel, p.Detail)
		}
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误：%v\n", err)
		return 1
	}

	viewerPath := filepath.Join(targetDir, "viewer.html")
	fmt.Printf("\n✅ 离线 HTML 查看器导出完成（耗时 %s）：\n", time.Since(start).Round(time.Millisecond))
	fmt.Printf("   输出目录：%s\n", targetDir)
	fmt.Printf("   离线网页：%s\n", viewerPath)
	fmt.Printf("   数据摘要：%d 个会话 | %d 条消息 | %d 个媒体附件（%s）\n",
		manifest.ConvCount, manifest.MessageCount, manifest.MediaCount, formatBytesHuman(manifest.MediaBytes))
	if hasGraphicalSession() && os.Geteuid() != 0 {
		if openErr := platform.OpenPath(viewerPath); openErr == nil {
			fmt.Println("   已在默认浏览器中打开 viewer.html。")
			return 0
		}
	}
	fmt.Printf("   打开方式：直接在浏览器双击上述 viewer.html，或执行 xdg-open %q\n", viewerPath)
	return 0
}

func runInteractiveCLIFallback(ctx context.Context, reason string, req session.HeadlessExportRequest) int {
	fmt.Printf("============================================================\n")
	fmt.Printf("  %s (%s) %s · 离线 HTML 查看器导出模式 (%s)\n",
		platform.AppName, platform.AppNameEn, platform.AppVersion, platform.PlatformLabel())
	fmt.Printf("============================================================\n")
	if strings.TrimSpace(reason) != "" {
		fmt.Printf("说明：%s\n", reason)
		fmt.Printf("已自动切换至离线 HTML 查看器导出模式，导出后可直接在本机浏览器中离线浏览全部聊天记录。\n\n")
	}

	env := session.InspectEnvironment(req.SourceRoot, req.TargetPID)
	if env.DiscoverErr != nil {
		fmt.Printf("数据目录：未自动检测到（%v）\n", env.DiscoverErr)
	} else {
		fmt.Printf("数据目录：✅ %s（共 %d 个库 / %d 个加密库）\n", env.Layout.WeComRoot, len(env.AllDBs), len(env.EncryptedDBs))
	}
	if env.Doctor.ClientPID > 0 {
		fmt.Printf("行云进程：✅ PID=%d (%s)\n", env.Doctor.ClientPID, env.Doctor.Signature)
	} else {
		fmt.Printf("行云进程：⚠️ 未检测到运行中的三峡行云\n")
	}
	if env.Doctor.Advice != "" {
		fmt.Printf("诊断建议：%s\n", env.Doctor.Advice)
	}

	if env.NeedsSudo {
		exePath, _ := os.Executable()
		if exePath == "" {
			exePath = "./wememo"
		}
		fmt.Printf("\n⚠️ 当前为非 root 权限且无法读取行云进程内存。\n")
		fmt.Printf("   请复制以下命令使用 sudo 运行，即可自动提取密钥并生成本机可浏览的离线 HTML 查看器：\n")
		fmt.Printf("   sudo %q --export-html %q\n\n", exePath, session.DefaultHeadlessExportDir())
		return 1
	}

	reader := bufio.NewReader(os.Stdin)
	fmt.Println()
	if env.DiscoverErr != nil {
		fmt.Printf("请输入三峡行云数据目录路径（回车退出）：")
		line, _ := reader.ReadString('\n')
		line = strings.TrimSpace(line)
		if line == "" {
			return 1
		}
		req.SourceRoot = line
	}

	defaultTarget := strings.TrimSpace(req.TargetDir)
	if defaultTarget == "" {
		defaultTarget = session.DefaultHeadlessExportDir()
	}
	fmt.Printf("导出目录 [默认 %s]：", defaultTarget)
	if line, err := reader.ReadString('\n'); err == nil {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			defaultTarget = trimmed
		}
	}
	req.TargetDir = defaultTarget

	fmt.Printf("媒体附件模式（1=轻量图片语音及<20MiB文件 [默认], 2=全部完整媒体, 3=仅文本）：")
	if line, err := reader.ReadString('\n'); err == nil {
		switch strings.TrimSpace(line) {
		case "2", "full":
			req.MediaMode = openexport.MediaModeFull
		case "3", "none":
			req.MediaMode = openexport.MediaModeNone
		default:
			req.MediaMode = openexport.MediaModeLight
		}
	}

	fmt.Printf("是否同时导出 CSV / 扁平 SQLite？[y/N]：")
	if line, err := reader.ReadString('\n'); err == nil {
		ans := strings.ToLower(strings.TrimSpace(line))
		if ans == "y" || ans == "yes" {
			req.IncludeCSV = true
			req.IncludeSQLite = true
		}
	}

	fmt.Println()
	return runCLIExportHTML(ctx, req)
}

func isInteractiveTTY() bool {
	inInfo, err1 := os.Stdin.Stat()
	outInfo, err2 := os.Stdout.Stat()
	if err1 != nil || err2 != nil {
		return false
	}
	return (inInfo.Mode()&os.ModeCharDevice) != 0 && (outInfo.Mode()&os.ModeCharDevice) != 0
}

func formatBytesHuman(b int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case b >= gb:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%d B", b)
	}
}
