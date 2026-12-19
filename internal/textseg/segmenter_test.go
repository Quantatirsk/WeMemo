package textseg

import (
	"fmt"
	"strings"
	"testing"
)

func TestAnalyzerPreservesCompoundProperNounsAndFiltersColloquialNoise(t *testing.T) {
	defer ReleaseIdle()

	an := AcquireAnalyzer(DomainEntities{
		Persons:     []string{"彭志", "林知夏", "周明远"},
		Depts:       []string{"审计三处", "审计管理处", "信息中心"},
		GroupTitles: []string{"数智化审计工作组", "集团公司数字化工作联络群", "3C分C"},
		DocStems:    []string{"审计承诺书", "整改底稿"},
	})

	sess := an.NewPhraseSession()
	docs := []string{
		"数智化审计 关于开展三峡集团数智化审计平台建设方案评审的通知 谢谢老师",
		"数智化审计 三峡集团数智化审计平台消费OA系统非结构化数据接口联调 下午好",
		"数智化审计 推进三峡集团数智化审计平台一期上线测试与非结构化数据接入 多谢",
		"集团公司数字化 请报送三峡集团数智化审计平台本周总体进展情况 彭志同志辛苦了",
		"集团公司数字化 三峡集团数字化工作台账已同步汇总 明天上午再核对",
	}

	localTF := make(map[string]int)
	globalDF := make(map[string]int)
	for _, d := range docs {
		terms := sess.ExtractDocTerms(d)
		for _, term := range terms {
			localTF[term]++
			globalDF[term]++
		}
	}

	kws := sess.RankClusterKeywords(localTF, globalDF, len(docs), float64(len(docs)), 5)
	label := BuildTopicLabel(kws, "数智化审计工作组", 0)
	if !strings.Contains(label, "三峡集团数智化审计平台") {
		t.Fatalf("expected intact proper noun '三峡集团数智化审计平台' in label, got label=%q kws=%v", label, kws)
	}
	for _, forbidden := range []string{"三峡集团数", "峡集团数智", "智化审计平", "老师", "多谢", "下午", "上午", "彭志", "彭志同志"} {
		for _, kw := range kws {
			if kw == forbidden || strings.Contains(kw, "彭志") {
				t.Fatalf("unexpected chopped/noisy/person keyword %q in %v", kw, kws)
			}
		}
	}
}

func TestWordFrequenciesPOSFilteringAndCompoundPreservation(t *testing.T) {
	defer ReleaseIdle()

	an := AcquireAnalyzer(DomainEntities{
		Persons: []string{"彭志", "赵梦然"},
		Depts:   []string{"审计三处"},
	})

	msgs := []string{
		"明天下午去会议室评审三峡集团数智化审计平台方案，多谢彭志老师",
		"上午会议室讨论非结构化数据接口测试，应该没问题",
		"会议室已预定，下午把非结构化数据方案带过来",
		"审计三处整改底稿与知识图谱接口测试全部通过",
		"整改底稿与知识图谱数据核对完成，请赵梦然复核",
	}
	freqs := an.WordFrequencies(msgs)
	if len(freqs) == 0 {
		t.Fatal("expected non-empty word frequencies")
	}
	got := make(map[string]int, len(freqs))
	for _, wf := range freqs {
		got[wf.Word] = wf.Count
	}
	if got["会议室"] < 3 {
		t.Fatalf("expected 会议室 >= 3, got %+v", freqs)
	}
	if got["非结构化数据"] < 2 {
		t.Fatalf("expected 非结构化数据 >= 2, got %+v", freqs)
	}
	for _, banned := range []string{"彭志", "赵梦然", "老师", "多谢", "下午", "上午", "应该", "明天"} {
		if _, leaked := got[banned]; leaked {
			t.Fatalf("noisy/person word %q leaked into word cloud: %+v", banned, freqs)
		}
	}
}

func TestSanitizeTextStripsMultilineSpeakerPrefixes(t *testing.T) {
	in := "张三: 数智化审计方案评审\n外部顾问: 请查收附件\n李四：同意推进"
	out := SanitizeText(in)
	for _, leaked := range []string{"张三", "外部顾问", "李四"} {
		if strings.Contains(out, leaked) {
			t.Fatalf("speaker prefix %q was not stripped from multiline snippet: %q", leaked, out)
		}
	}
	if !strings.Contains(out, "数智化审计方案评审") || !strings.Contains(out, "请查收附件") {
		t.Fatalf("message body unexpectedly stripped: %q", out)
	}
}

func TestNormalizeEntitiesDeterministicSignatureAboveCap(t *testing.T) {
	deptsA := make([]string, 1200)
	deptsB := make([]string, 1200)
	for i := 0; i < 1200; i++ {
		name := fmt.Sprintf("部门%04d", i)
		deptsA[i] = name
		deptsB[1199-i] = name
	}
	sigA := entitySignature(normalizeEntities(DomainEntities{Depts: deptsA}))
	sigB := entitySignature(normalizeEntities(DomainEntities{Depts: deptsB}))
	if sigA != sigB {
		t.Fatalf("entitySignature varied with input order above capN: %d vs %d", sigA, sigB)
	}
}
