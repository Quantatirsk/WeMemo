package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"wememo/internal/crypto"
	"wememo/internal/offline"
	"wememo/internal/platform"
	"wememo/internal/session"
)

func runCLIDoctor(sourceRoot string) int {
	env := session.InspectEnvironment(sourceRoot)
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

func runCLIKeyStatus(sourceRoot string) int {
	env := session.InspectEnvironment(sourceRoot)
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

func runCLIKeyExtract(sourceRoot, keysOut string) int {
	res := session.ExtractKeys(sourceRoot, keysOut, nil)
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

func runCLIExportOffline(ctx context.Context, req session.ExportRequest) int {
	start := time.Now()
	lastPct := -1
	lastStage := ""
	manifest, targetDir, err := session.RunHeadlessExport(ctx, req, func(p offline.ExportProgress) {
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

	fmt.Printf("\n✅ 离线副本导出并自检完成（耗时 %s）：\n", time.Since(start).Round(time.Millisecond))
	fmt.Printf("   输出目录：%s\n", targetDir)
	fmt.Printf("   数据摘要：%d 个会话 | %d 条消息 | %d 个用户 | %d 个明文数据库\n",
		manifest.Conversations, manifest.Messages, manifest.Users, len(manifest.DBFiles))
	fmt.Printf("   媒体资源：%d 个附件（%s）| %d 个头像 | 跳过超大文件 %d 个\n",
		manifest.MediaCount, formatBytesHuman(manifest.MediaBytes), manifest.AvatarCount, manifest.SkippedLargeFiles)
	fmt.Printf("   下一步：将整个目录拷贝到 Windows/macOS 电脑，在「%s (%s)」中选择打开该离线副本即可直接浏览。\n",
		platform.AppName, platform.AppNameEn)
	return 0
}

func runInteractiveCLIFallback(ctx context.Context, reason string, req session.ExportRequest) int {
	fmt.Printf("============================================================\n")
	fmt.Printf("  %s (%s) %s · 离线副本采集模式 (%s)\n",
		platform.AppName, platform.AppNameEn, platform.AppVersion, platform.PlatformLabel())
	fmt.Printf("============================================================\n")
	if strings.TrimSpace(reason) != "" {
		fmt.Printf("说明：%s\n", reason)
		fmt.Printf("已自动切换至离线数据副本采集模式，可将本机数据脱密打包后拷贝至 Windows/macOS 打开。\n\n")
	}

	env := session.InspectEnvironment(req.SourceRoot)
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
		fmt.Printf("   请复制以下命令使用 sudo 运行，即可自动提取密钥并导出完整离线副本：\n")
		fmt.Printf("   sudo %q --export-offline %q --skip-network-avatars\n\n", exePath, platform.DefaultOfflineBundleDir())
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
		defaultTarget = platform.DefaultOfflineBundleDir()
	}
	fmt.Printf("离线副本输出目录 [默认 %s]：", defaultTarget)
	if line, err := reader.ReadString('\n'); err == nil {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			defaultTarget = trimmed
		}
	}
	req.TargetDir = defaultTarget

	fmt.Printf("是否包含超过 20 MiB 的大附件？[Y/n]：")
	if line, err := reader.ReadString('\n'); err == nil {
		ans := strings.ToLower(strings.TrimSpace(line))
		req.IncludeLargeFiles = ans != "n" && ans != "no"
	}

	fmt.Printf("是否为内网/断网环境（跳过联网下载头像）？[y/N]：")
	if line, err := reader.ReadString('\n'); err == nil {
		ans := strings.ToLower(strings.TrimSpace(line))
		req.SkipNetworkAvatars = ans == "y" || ans == "yes"
	}

	fmt.Println()
	return runCLIExportOffline(ctx, req)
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
