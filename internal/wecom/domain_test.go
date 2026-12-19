package wecom

import "testing"

func TestBotHygieneUnifiedAcrossAllKeywords(t *testing.T) {
	botTitles := []string{
		"文件传输助手", "服务通知", "三峡小助手", "IT服务台", "告警机器人",
		"系统通知", "邮件提醒", "待办提醒", "审批待办", "移动OA通知", "新版OA",
		"每日健康上报", "企业邮箱", "智能客服", "微盘动态", "微信团队",
	}
	for _, title := range botTitles {
		if !IsBotTitle(title) {
			t.Fatalf("expected IsBotTitle(%q) == true", title)
		}
	}
	if IsBotTitle("数智化审计项目推进群") {
		t.Fatal("normal work group falsely flagged as bot")
	}
	if !IsBotParticipant("11006", "普通名称", "项目群", false) {
		t.Fatal("expected UID 11006 to be detected as bot participant")
	}
	if !IsBotParticipant("20001", "审批待办", "项目群", false) {
		t.Fatal("expected 待办 keyword to be detected as bot participant")
	}
	isBot, isBroadcast := ClassifyConversationHygiene("dm", "未知推送号", "", 2, 15, 0, 15)
	if !isBot || isBroadcast {
		t.Fatalf("expected one-way departless DM to be classified as bot, got bot=%v broadcast=%v", isBot, isBroadcast)
	}
	isBot, isBroadcast = ClassifyConversationHygiene("group", "全员宣贯大群", "", 120, 60, 0, 60)
	if isBot || !isBroadcast {
		t.Fatalf("expected large zero-self group to be broadcast, got bot=%v broadcast=%v", isBot, isBroadcast)
	}
}

func TestResolveDeptHierarchyAndCycleGuard(t *testing.T) {
	depts := map[int64]DeptNode{
		1:  {RID: 1, ParentRID: 0, Name: "集团总部"},
		10: {RID: 10, ParentRID: 1, Name: "审计部"},
		11: {RID: 11, ParentRID: 10, Name: "数智审计处"},
		90: {RID: 90, ParentRID: 91, Name: "环节点A"},
		91: {RID: 91, ParentRID: 90, Name: "环节点B"},
	}
	lvl, leaf, l2, path := ResolveDeptHierarchy(depts, 11)
	if lvl != 3 || leaf != "数智审计处" || l2 != "审计部" || path != "集团总部 / 审计部 / 数智审计处" {
		t.Fatalf("unexpected hierarchy: lvl=%d leaf=%q l2=%q path=%q", lvl, leaf, l2, path)
	}
	// Must terminate cleanly on malformed cycle in SQLite DEPARTMENT table.
	lvl, leaf, _, _ = ResolveDeptHierarchy(depts, 90)
	if lvl != 2 || leaf != "环节点A" {
		t.Fatalf("cycle guard failed: lvl=%d leaf=%q", lvl, leaf)
	}
}

func TestEnterpriseArchetypesAndLexiconScoring(t *testing.T) {
	if len(EnterpriseArchetypes) != 6 {
		t.Fatalf("expected 6 enterprise archetypes, got %d", len(EnterpriseArchetypes))
	}
	raw := ScoreLexiconArchetypes("今天完成审计整改底稿核查与疑点线索排查")
	vals, dom := NormalizeArchetypeScores(&raw)
	if dom != "investigation" || vals[0] <= 0 {
		t.Fatalf("expected investigation dominant, got dom=%q vals=%v", dom, vals)
	}
	shares, sdom := ShareArchetypeScores(&raw)
	if sdom != "investigation" || shares[0] <= 0.5 {
		t.Fatalf("expected investigation share > 0.5, got dom=%q shares=%v", sdom, shares)
	}
}
