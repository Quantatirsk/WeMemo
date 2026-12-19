// Package wecom centralizes pure in-process WeCom enterprise domain rules shared across
// engine, knowledge graph (kg), and full-history archive (glimmer):
//   - System & bot conversation/participant hygiene classification
//   - 6-axis enterprise knowledge-worker archetype definitions & lexicon fallback scoring
//   - Cycle-safe organizational department hierarchy traversal & L2 business-unit roll-up
package wecom

import (
	"math"
	"path/filepath"
	"strings"
)

// IsSupportedDocument reports whether a filename extension is eligible for document extraction
// and archive document indexing/reading across engine, docindex, and MCP tools.
func IsSupportedDocument(fileName string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(fileName))) {
	case ".docx", ".doc", ".pdf", ".pptx", ".ppt", ".xlsx", ".xls", ".odt", ".rtf", ".epub",
		".txt", ".md", ".csv", ".json", ".yml", ".yaml", ".html", ".htm":
		return true
	default:
		return false
	}
}

// SystemBotUID is WeCom's built-in system / WeDrive notification sender UID.
const SystemBotUID = "11006"

// botTitleKeywords is the single canonical keyword table for automated notification,
// assistant, OA, and system conversations across indexing, expert recall, and Glimmer analytics.
var botTitleKeywords = []string{
	"文件传输助手",
	"服务通知",
	"小助手",
	"服务台",
	"机器人",
	"系统通知",
	"邮件提醒",
	"待办提醒",
	"提醒",
	"通知",
	"待办",
	"移动oa",
	"新版oa",
	"健康上报",
	"企业邮箱",
	"智能客服",
	"微盘",
	"微信团队",
}

// IsBotTitle reports whether a conversation or sender title belongs to an automated system/assistant channel.
func IsBotTitle(title string) bool {
	low := strings.ToLower(strings.TrimSpace(title))
	if low == "" {
		return false
	}
	for _, kw := range botTitleKeywords {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// IsBotParticipant reports whether a participant row represents a system bot or notification channel.
func IsBotParticipant(uid, name, convTitle string, convIsBot bool) bool {
	trimmedUID := strings.TrimSpace(uid)
	if convIsBot || trimmedUID == "" || trimmedUID == SystemBotUID {
		return true
	}
	return IsBotTitle(name) || IsBotTitle(convTitle)
}

// ClassifyConversationHygiene determines whether a WeCom conversation is an automated bot/notification
// channel or a low-participation broadcast group.
func ClassifyConversationHygiene(
	category, title, peerDept string,
	memberCount, totalMsgs, selfMsgs, otherMsgs int,
) (isBot, isBroadcast bool) {
	cat := strings.ToLower(strings.TrimSpace(category))
	isBot = cat == "app" || cat == "system" || cat == "filehelper" || cat == "wedoc" || IsBotTitle(title)
	if cat == "dm" && !isBot && selfMsgs == 0 && otherMsgs >= 10 && strings.TrimSpace(peerDept) == "" {
		// One-way automated notification DMs misclassified as normal DMs with no org department.
		isBot = true
	}
	if cat == "group" && !isBot {
		selfRatio := 0.0
		if totalMsgs > 0 {
			selfRatio = float64(selfMsgs) / float64(totalMsgs)
		}
		if (totalMsgs >= 20 && selfMsgs == 0) || (memberCount >= 40 && selfRatio < 0.02) {
			isBroadcast = true
		}
	}
	return isBot, isBroadcast
}

// DeptNode describes one row in the WeCom DEPARTMENT hierarchy.
type DeptNode struct {
	RID       int64
	ParentRID int64
	Name      string
}

// ResolveDeptHierarchy walks ancestor departments with cycle protection and returns:
//   - level: 1 for enterprise root, 2 for L2 business unit / HQ division, etc.
//   - leafName: immediate department name
//   - l2Name: primary Level-2 business unit / HQ division (or root name if level == 1)
//   - fullPath: "Root / L2 / ... / Leaf"
func ResolveDeptHierarchy(depts map[int64]DeptNode, deptRID int64) (level int, leafName, l2Name, fullPath string) {
	if len(depts) == 0 || deptRID <= 0 {
		return 0, "", "", ""
	}
	var chain []string
	visited := make(map[int64]struct{}, 12)
	cur := deptRID
	for cur > 0 {
		if _, loop := visited[cur]; loop {
			break
		}
		visited[cur] = struct{}{}
		rec, ok := depts[cur]
		if !ok {
			break
		}
		if name := strings.TrimSpace(rec.Name); name != "" {
			chain = append(chain, name)
		}
		if rec.ParentRID <= 0 || rec.ParentRID == cur {
			break
		}
		cur = rec.ParentRID
	}
	if len(chain) == 0 {
		return 0, "", "", ""
	}
	leafName = chain[0]
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	level = len(chain)
	fullPath = strings.Join(chain, " / ")
	if len(chain) >= 2 {
		l2Name = chain[1]
	} else {
		l2Name = chain[0]
	}
	return level, leafName, l2Name, fullPath
}

// ArchetypeSpec defines one axis of the 6-axis enterprise knowledge-worker archetype model,
// carrying both the semantic embedding anchor prompt and the offline L1 lexicon keywords.
type ArchetypeSpec struct {
	Key      string
	Label    string
	Subtitle string
	Prompt   string
	Lexicon  []string
}

// ArchetypeAxisKeys lists the 6 canonical enterprise work archetype keys in fixed radar order.
var ArchetypeAxisKeys = [6]string{
	"investigation",
	"decision",
	"delivery",
	"liaison",
	"knowledge",
	"urgent",
}

// EnterpriseArchetypes defines the 6 canonical enterprise work archetype axes shared by
// semantic vector excess-mass scoring (internal/kg) and offline lexicon approximation (internal/glimmer).
var EnterpriseArchetypes = [6]ArchetypeSpec{
	{
		Key:      "investigation",
		Label:    "专项攻坚",
		Subtitle: "调研核查 · 数据比对 · 疑点分析",
		Prompt:   "专项调研 线索核查 数据比对 疑点分析 深入排查 抽样验证 现场检查 问题发现",
		Lexicon: []string{
			"调研", "核查", "核实", "比对", "数据", "底稿", "疑点", "线索", "抽查", "取证", "分析", "排查",
			"盘点", "穿透", "明细", "口径", "模型", "治理", "台账", "统计", "问题清单", "复核", "审计", "检查",
			"整改", "测算", "验证", "测试",
		},
	},
	{
		Key:      "decision",
		Label:    "方案评审",
		Subtitle: "架构设计 · 拍板定稿 · 审批立项",
		Prompt:   "方案评审 最终确定 拍板结论 架构设计 审批立项 技术选型 专家评审 决策意见",
		Lexicon: []string{
			"方案", "评审", "架构", "设计", "立项", "审批", "定稿", "拍板", "建议", "决策", "选型", "评估",
			"讨论", "可行性", "规划", "需求", "招标", "采购", "预算", "合同", "意见", "原则", "思路", "框架",
			"路线", "试点",
		},
	},
	{
		Key:      "delivery",
		Label:    "进度推进",
		Subtitle: "节点督办 · 里程碑验收 · 上线交付",
		Prompt:   "进度同步 节点督办 里程碑验收 上线发布 排期计划 按时完成 提测部署 交付清单",
		Lexicon: []string{
			"进度", "推进", "节点", "里程碑", "上线", "交付", "部署", "完成", "验收", "排期", "计划", "截止",
			"跟进", "催一下", "双周", "周报", "清单", "督办", "落实", "闭环", "任务", "迭代", "发布", "迁移",
			"同步", "安排",
		},
	},
	{
		Key:      "liaison",
		Label:    "跨部沟通",
		Subtitle: "外部对接 · 会议请示 · 汇报协调",
		Prompt:   "跨部门协调 外部对接 会议报名 领导请示 汇报材料 邀请函 沟通衔接 配合支持",
		Lexicon: []string{
			"对接", "沟通", "协调", "会议", "开会", "请示", "汇报", "联系", "确认", "通知", "邀请", "参会",
			"会议室", "领导", "部门", "处室", "外部", "协同", "拉群", "转达", "反馈", "宣贯", "论坛", "交流",
			"拜访", "接待",
		},
	},
	{
		Key:      "knowledge",
		Label:    "材料撰写",
		Subtitle: "报告方案 · 演讲稿 · 制度沉淀",
		Prompt:   "报告撰写 演讲稿 案例申报 方案修改 终稿复核 制度修订 操作手册 经验总结沉淀",
		Lexicon: []string{
			"报告", "材料", "PPT", "ppt", "演讲", "口述稿", "初稿", "终稿", "修订", "撰写", "总结", "制度",
			"手册", "指南", "规范", "文档", "案例", "论文", "申报", "提纲", "纪要", "模板", "汇编", "培训",
			"课件", "分享", "稿子", "修改",
		},
	},
	{
		Key:      "urgent",
		Label:    "紧急响应",
		Subtitle: "报错排查 · 权限故障 · 应急处置",
		Prompt:   "紧急报错 异常故障 权限问题 无法访问 宕机排查 紧急修复 临时处置 系统崩溃",
		Lexicon: []string{
			"报错", "异常", "故障", "权限", "登录", "验证码", "挂了", "紧急", "加急", "立刻", "马上", "尽快",
			"超时", "失败", "打不开", "bug", "BUG", "修复", "恢复", "应急", "卡住", "连不上", "无法", "急",
			"救火", "崩溃", "重启",
		},
	},
}

// ArchetypeLabel returns the human-readable Chinese label for an archetype key.
func ArchetypeLabel(key string) string {
	for _, ax := range EnterpriseArchetypes {
		if ax.Key == key {
			return ax.Label
		}
	}
	return ""
}

// ScoreLexiconArchetypes scores a message text against the 6 offline lexicon buckets (capped at 3.0/axis).
func ScoreLexiconArchetypes(text string) [6]float64 {
	var out [6]float64
	if text == "" {
		return out
	}
	for ax := 0; ax < len(EnterpriseArchetypes); ax++ {
		var s float64
		for _, kw := range EnterpriseArchetypes[ax].Lexicon {
			if strings.Contains(text, kw) {
				s += 1.0
				if s >= 3.0 {
					break
				}
			}
		}
		out[ax] = s
	}
	return out
}

// NormalizeArchetypeScores scales raw 6-axis scores to 0..92 radar values and identifies the dominant axis key.
func NormalizeArchetypeScores(arr *[6]float64) ([]float64, string) {
	vals := make([]float64, 6)
	if arr == nil {
		return vals, ""
	}
	maxV := 0.0
	domIdx := -1
	for i := 0; i < 6; i++ {
		if arr[i] > maxV {
			maxV = arr[i]
			domIdx = i
		}
	}
	if maxV <= 0 {
		return vals, ""
	}
	for i := 0; i < 6; i++ {
		vals[i] = math.Round(math.Min(100, (arr[i]/maxV)*92.0)*10) / 10
	}
	return vals, EnterpriseArchetypes[domIdx].Key
}

// ShareArchetypeScores normalizes raw 6-axis scores into unit-sum shares (3 decimal places) and dominant axis key.
func ShareArchetypeScores(arr *[6]float64) ([]float64, string) {
	shares := make([]float64, 6)
	if arr == nil {
		return shares, ""
	}
	sum := 0.0
	bestIdx := 0
	bestV := -1.0
	for i := 0; i < 6; i++ {
		sum += arr[i]
		if arr[i] > bestV {
			bestV = arr[i]
			bestIdx = i
		}
	}
	if sum <= 0 {
		return shares, ""
	}
	for i := 0; i < 6; i++ {
		shares[i] = math.Round((arr[i]/sum)*1000) / 1000
	}
	return shares, EnterpriseArchetypes[bestIdx].Key
}
