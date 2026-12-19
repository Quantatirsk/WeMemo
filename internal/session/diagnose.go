package session

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wememo/internal/crypto"
	"wememo/internal/platform"
	"wememo/internal/protobuf"
)

// EnvInspection captures the unified result of discovering the local WeCom layout,
// classifying plaintext vs encrypted databases, checking cached keys, and running doctor diagnostics.
type EnvInspection struct {
	Layout       *platform.WeComLayout
	DiscoverErr  error
	AllDBs       []string
	EncryptedDBs []string
	CachedKeys   map[string]crypto.DBKey
	Doctor       crypto.DoctorReport
	NeedsSudo    bool
}

// InspectEnvironment discovers local WeCom databases, checks key cache coverage, and runs
// platform/process doctor diagnostics in one place for desktop, CLI, and fallback web adapters.
func InspectEnvironment(sourceRoot string, targetPID int) EnvInspection {
	layout, all, encrypted, err := DiscoverLayoutDBs(sourceRoot)
	rep := crypto.RunDoctor(all, targetPID)
	cached := crypto.LoadMatchingContexts(encrypted)

	needsSudo := len(encrypted) > 0 &&
		len(cached) < len(encrypted) &&
		!rep.IsRoot &&
		rep.TaskPortOK != nil &&
		!*rep.TaskPortOK

	return EnvInspection{
		Layout:       layout,
		DiscoverErr:  err,
		AllDBs:       all,
		EncryptedDBs: encrypted,
		CachedKeys:   cached,
		Doctor:       rep,
		NeedsSudo:    needsSudo,
	}
}

// DiscoverLayoutDBs discovers the local WeCom layout and returns deduplicated existing DB paths
// along with the subset that are encrypted (non-plaintext SQLite).
func DiscoverLayoutDBs(sourceRoot string) (*platform.WeComLayout, []string, []string, error) {
	layout, err := platform.DiscoverWeComLayout(sourceRoot)
	if err != nil {
		return nil, nil, nil, err
	}
	descs := layout.DBDescriptors()
	var all, encrypted []string
	seen := make(map[string]struct{}, len(descs))
	for _, d := range descs {
		p := d.Path
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		if st, serr := os.Stat(p); serr != nil || st.IsDir() {
			continue
		}
		all = append(all, p)
		if !crypto.IsPlaintextSQLite(p) {
			encrypted = append(encrypted, p)
		}
	}
	return layout, all, encrypted, nil
}

// ExtractKeysResult summarizes a key extraction attempt across local WeCom databases.
type ExtractKeysResult struct {
	OK           bool
	AllPlaintext bool
	Matched      int
	Total        int
	TotalDBs     int
	Layout       *platform.WeComLayout
	KeyStorePath string
	Message      string
	Keys         map[string]crypto.DBKey
	Err          error
}

// ExtractKeys extracts and caches decryption keys for all encrypted WeCom databases in sourceRoot,
// including sibling candidate profiles when multiple message directories exist under the same root,
// optionally exporting a portable keys.json copy to keysOut.
func ExtractKeys(sourceRoot, keysOut string, targetPID int, checkCancel func() error) ExtractKeysResult {
	layout, all, encrypted, err := DiscoverLayoutDBs(sourceRoot)
	if err != nil {
		return ExtractKeysResult{
			OK:           false,
			KeyStorePath: crypto.KeyStorePath(),
			Message:      "未检测到三峡行云数据目录：" + err.Error(),
			Err:          err,
		}
	}

	scanTargets := collectMultiProfileEncryptedDBs(layout, encrypted)

	if len(scanTargets) == 0 {
		return ExtractKeysResult{
			OK:           true,
			AllPlaintext: true,
			Matched:      len(all),
			Total:        len(all),
			TotalDBs:     len(all),
			Layout:       layout,
			KeyStorePath: crypto.KeyStorePath(),
			Message:      "全部数据库为明文 SQLite，无需提取密钥。",
		}
	}
	found, msg := crypto.LocalSession(scanTargets, targetPID, checkCancel)
	res := ExtractKeysResult{
		OK:           len(found) > 0,
		Matched:      len(found),
		Total:        len(scanTargets),
		TotalDBs:     len(all),
		Layout:       layout,
		KeyStorePath: crypto.KeyStorePath(),
		Message:      msg,
		Keys:         found,
	}
	if strings.TrimSpace(keysOut) != "" && len(found) > 0 {
		if err := ExportKeysFile(keysOut, found); err != nil {
			res.Err = err
		}
	}
	return res
}

// ExportKeysFile writes verified database keys to a portable keys.json path and repairs
// ownership when running under sudo.
func ExportKeysFile(outPath string, found map[string]crypto.DBKey) error {
	trimmed := strings.TrimSpace(outPath)
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		abs = filepath.Clean(trimmed)
	}
	ks := crypto.NewKeyStoreWithPaths(abs)
	if _, err := ks.SaveKeys(found); err != nil {
		return err
	}
	platform.ChownToSudoUser(abs)
	return nil
}

// FormatDoctorReport renders a human-readable diagnostic report for terminal output.
func FormatDoctorReport(rep crypto.DoctorReport) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("=== %s %s · 环境与权限诊断 ===\n", platform.AppName, platform.AppVersion))
	sb.WriteString(fmt.Sprintf("平台：%s\n", rep.Platform))
	sb.WriteString(fmt.Sprintf("密钥缓存：%s\n", rep.KeyStorePath))
	perm := "普通用户"
	if rep.IsRoot {
		perm = "root (sudo)"
	}
	sess := "本机终端/桌面"
	if rep.IsSSH {
		sess = "SSH 会话"
	}
	sb.WriteString(fmt.Sprintf("当前权限：%s | 会话：%s\n", perm, sess))
	if rep.SIPStatus != "" {
		sipLabel := rep.SIPStatus
		switch rep.SIPStatus {
		case "disabled":
			sipLabel = "已关闭（允许本地调试读取）"
		case "debug_allowed":
			sipLabel = "已开启（已放行调试限制）"
		case "enabled":
			sipLabel = "已开启（调试保护生效，会拦截 Hardened Runtime 进程内存读取）"
		}
		sb.WriteString(fmt.Sprintf("macOS SIP 状态：%s\n", sipLabel))
	}
	if rep.ClientPID > 0 {
		sb.WriteString(fmt.Sprintf("三峡行云进程：PID=%d | 签名=%s\n可执行文件：%s\n", rep.ClientPID, rep.Signature, rep.ClientExe))
		cs := platform.DetectXingyunClient()
		if cs.LoggedIn {
			if cs.OpenDBsKnown {
				sb.WriteString(fmt.Sprintf("登录状态：已登录 ✅（活跃会话库 %d 个）\n", cs.OpenDBs))
			} else {
				sb.WriteString("登录状态：已登录 ✅（活跃会话库：当前平台未统计）\n")
			}
		} else {
			sb.WriteString("登录状态：未登录（请先在三峡行云窗口扫码登录）\n")
		}
	} else {
		sb.WriteString("三峡行云进程：未运行\n")
	}
	if rep.TaskPortOK != nil {
		if *rep.TaskPortOK {
			sb.WriteString("task_for_pid：通过 ✅\n")
		} else {
			kr := -1
			if rep.TaskPortKR != nil {
				kr = *rep.TaskPortKR
			}
			sb.WriteString(fmt.Sprintf("task_for_pid：被拒绝 ❌ (kr=%d)\n", kr))
		}
	}
	sb.WriteString(fmt.Sprintf("检测到的数据库 (%d 个)：\n", len(rep.Databases)))
	for _, db := range rep.Databases {
		state := "待匹配密钥"
		if db.Status == "plaintext" {
			state = "明文可直接读取 ✅"
		} else if db.CachedKey {
			state = "已命中校验密钥 ✅"
		}
		sb.WriteString(fmt.Sprintf("  - %s (%.2f MiB, %s, page=%d) -> %s\n",
			db.Path, float64(db.Size)/(1024*1024), db.Status, db.PageSize, state))
	}
	sb.WriteString("\n建议：" + rep.Advice + "\n")
	return sb.String()
}

// FormatProfileCandidatesSummary renders all discovered message-capable profile directories
// so --doctor transparently distinguishes total discovered directories from the currently selected one.
func FormatProfileCandidatesSummary(layout *platform.WeComLayout) string {
	if layout == nil || len(layout.CandidateProfiles) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("发现的消息目录：共 %d 个（当前选中 1 个：%s）\n", len(layout.CandidateProfiles), layout.ProfileDir))
	for i, c := range layout.CandidateProfiles {
		tag := "  "
		if c.Selected {
			tag = "* "
		}
		sidecar := "无 WAL/SHM"
		switch {
		case c.HasWAL && c.HasSHM:
			sidecar = "有 WAL+SHM"
		case c.HasWAL:
			sidecar = "有 WAL"
		case c.HasSHM:
			sidecar = "有 SHM"
		}
		modStr := "未知时间"
		if c.ModTimeUnix > 0 {
			modStr = time.Unix(c.ModTimeUnix, 0).In(protobuf.BeijingTZ).Format("2006-01-02 15:04:05")
		}
		selLabel := ""
		if c.Selected {
			selLabel = " [当前选中]"
		}
		sb.WriteString(fmt.Sprintf("  %s[%d] %s/%s (%.2f MiB, %s, 最近修改 %s)%s\n",
			tag, i+1, c.Scope, c.Hash, float64(c.SizeBytes)/(1024*1024), sidecar, modStr, selLabel))
	}
	return sb.String()
}

// collectMultiProfileEncryptedDBs collects encrypted DBs from the selected profile plus sibling candidates.
func collectMultiProfileEncryptedDBs(layout *platform.WeComLayout, primaryEncrypted []string) []string {
	scanTargets := append([]string(nil), primaryEncrypted...)
	if layout == nil {
		return scanTargets
	}
	seen := make(map[string]struct{}, len(scanTargets))
	for _, p := range scanTargets {
		seen[p] = struct{}{}
	}
	for _, cand := range layout.CandidateProfiles {
		if cand.Selected || cand.Dir == "" {
			continue
		}
		alt, aerr := platform.DiscoverWeComLayout(cand.Dir)
		if aerr != nil || alt == nil {
			continue
		}
		for _, d := range alt.DBDescriptors() {
			p := d.Path
			if p == "" {
				continue
			}
			if _, dup := seen[p]; dup {
				continue
			}
			if st, serr := os.Stat(p); serr != nil || st.IsDir() {
				continue
			}
			if !crypto.IsPlaintextSQLite(p) {
				seen[p] = struct{}{}
				scanTargets = append(scanTargets, p)
			}
		}
	}
	return scanTargets
}
